package metrics

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/VitorJacom/my-agents/internal/workflow"
)

var (
	errSource     = errors.New("fonte de métricas inválida ou inacessível")
	errTokenMap   = errors.New("mapa de tokens inválido ou sem vínculo com o workflow")
	errTranscript = errors.New("transcrição inválida ou incompatível com o contexto")
)

func validSourcePath(path string) bool {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return false
	}
	for _, component := range strings.Split(path, string(filepath.Separator)) {
		if component == ".." {
			return false
		}
	}
	return true
}

// OpenSource confines explicit diagnostic inputs to regular files below the repository.
func OpenSource(repo, path string) (*os.File, error) {
	root, err := filepath.Abs(repo)
	if err != nil || !validSourcePath(path) {
		return nil, errSource
	}
	if filepath.IsAbs(path) {
		path, err = filepath.Rel(root, path)
		if err != nil {
			return nil, errSource
		}
	}
	if !filepath.IsLocal(path) {
		return nil, errSource
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil || !info.IsDir() {
		return nil, errSource
	}
	current := root
	for _, component := range strings.Split(filepath.Clean(path), string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err = os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, errSource
		}
	}
	if !info.Mode().IsRegular() {
		return nil, errSource
	}
	file, err := os.Open(current)
	if err != nil {
		return nil, errSource
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		file.Close()
		return nil, errSource
	}
	return file, nil
}

type TokenTotals struct {
	Input  int64  `json:"input_tokens"`
	Output int64  `json:"output_tokens"`
	Cache  *int64 `json:"cache_read_tokens"`
	Total  int64  `json:"total_tokens"`
}

type tokenSource struct {
	Runtime string `json:"runtime"`
	Path    string `json:"path"`
}

// WorkflowTokens aggregates only explicitly mapped contexts from verified workflow state.
func WorkflowTokens(repo, mappingPath string, contexts []workflow.ExecutionContext) (*TokenTotals, error) {
	if mappingPath == "" {
		return nil, nil
	}
	mapping, err := OpenSource(repo, mappingPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer mapping.Close()
	sources, err := readTokenMap(mapping, contexts)
	if err != nil {
		return nil, err
	}

	var totals *TokenTotals
	var seen []os.FileInfo
	missing := false
	for id, source := range sources {
		file, err := OpenSource(repo, filepath.Join(filepath.Dir(mappingPath), source.Path))
		if errors.Is(err, os.ErrNotExist) {
			missing = true
			continue
		}
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, errSource
		}
		for _, prior := range seen {
			if os.SameFile(prior, info) {
				file.Close()
				return nil, errTokenMap
			}
		}
		seen = append(seen, info)
		tokens, err := readTokens(file, id, source.Runtime)
		file.Close()
		if err != nil {
			return nil, err
		}
		if tokens == nil {
			missing = true
			continue
		}
		totals, err = addTokens(totals, tokens)
		if err != nil {
			return nil, err
		}
	}
	if missing {
		return nil, nil
	}
	return totals, nil
}

func readTokenMap(reader io.Reader, contexts []workflow.ExecutionContext) (map[string]tokenSource, error) {
	allowed := make(map[string]bool, len(contexts))
	for _, context := range contexts {
		allowed[context.ContextID] = true
	}
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errTokenMap
	}
	sources := make(map[string]tokenSource)
	paths := make(map[string]bool)
	for dec.More() {
		key, err := dec.Token()
		id, ok := key.(string)
		if err != nil || !ok || !validConversationID(id) || !allowed[id] {
			return nil, errTokenMap
		}
		if _, duplicate := sources[id]; duplicate {
			return nil, errTokenMap
		}
		var source tokenSource
		if err := dec.Decode(&source); err != nil || (source.Runtime != "agy" && source.Runtime != "codex") {
			return nil, errTokenMap
		}
		if !filepath.IsLocal(source.Path) || !validSourcePath(source.Path) {
			return nil, errTokenMap
		}
		source.Path = filepath.Clean(source.Path)
		if paths[source.Path] {
			return nil, errTokenMap
		}
		paths[source.Path] = true
		sources[id] = source
	}
	if _, err := dec.Token(); err != nil {
		return nil, errTokenMap
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errTokenMap
	}
	return sources, nil
}

type tokenRow struct {
	Input          *int64  `json:"input_tokens"`
	Output         *int64  `json:"output_tokens"`
	Cache          *int64  `json:"cache_read_tokens"`
	ConversationID string  `json:"conversation_id"`
	CreatedAt      *string `json:"created_at"`
}

type codexEvent struct {
	Type    string `json:"type"`
	Payload struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Info struct {
			Total *struct {
				tokenRow
				Cached *int64 `json:"cached_input_tokens"`
				Total  *int64 `json:"total_tokens"`
			} `json:"total_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

func readTokens(reader io.Reader, id, runtime string) (*TokenTotals, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, 16<<20)
	var totals *TokenTotals
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var row tokenRow
		var reported *int64
		if runtime == "codex" {
			var event codexEvent
			if json.Unmarshal(scanner.Bytes(), &event) != nil {
				return nil, errTranscript
			}
			if event.Type == "session_meta" && event.Payload.ID != id {
				return nil, errTranscript
			}
			usage := event.Payload.Info.Total
			if event.Type != "event_msg" || event.Payload.Type != "token_count" || usage == nil {
				continue
			}
			row = usage.tokenRow
			row.Cache = usage.Cached
			reported = usage.Total
		} else {
			if json.Unmarshal(scanner.Bytes(), &row) != nil || (row.ConversationID != "" && row.ConversationID != id) {
				return nil, errTranscript
			}
			if row.CreatedAt != nil {
				if _, err := parseTimestamp(*row.CreatedAt); err != nil {
					return nil, errTranscript
				}
			}
		}
		if row.Input == nil && row.Output == nil && row.Cache == nil && reported == nil {
			continue
		}
		if row.Input == nil || row.Output == nil || *row.Input < 0 || *row.Output < 0 || (row.Cache != nil && *row.Cache < 0) {
			return nil, errTranscript
		}
		next := &TokenTotals{Input: *row.Input, Output: *row.Output, Cache: row.Cache}
		if next.Input > math.MaxInt64-next.Output {
			return nil, errTranscript
		}
		next.Total = next.Input + next.Output
		if reported != nil && *reported != next.Total {
			return nil, errTranscript
		}
		if runtime == "codex" {
			// Each snapshot already includes all earlier turns in the session.
			if totals != nil && (next.Input < totals.Input || next.Output < totals.Output) {
				return nil, errTranscript
			}
			totals = next
			continue
		}
		var err error
		totals, err = addTokens(totals, next)
		if err != nil {
			return nil, err
		}
	}
	if scanner.Err() != nil {
		return nil, errTranscript
	}
	return totals, nil
}

func addTokens(a, b *TokenTotals) (*TokenTotals, error) {
	if a == nil {
		return b, nil
	}
	if a.Total > math.MaxInt64-b.Total {
		return nil, errTranscript
	}
	sum := &TokenTotals{Input: a.Input + b.Input, Output: a.Output + b.Output, Total: a.Total + b.Total}
	if a.Cache != nil && b.Cache != nil {
		if *a.Cache > math.MaxInt64-*b.Cache {
			return nil, errTranscript
		}
		cache := *a.Cache + *b.Cache
		sum.Cache = &cache
	}
	return sum, nil
}
