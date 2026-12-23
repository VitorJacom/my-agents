package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// fifoMu serializes the append-and-trim transaction used by Record as well as
// direct TrimFIFO callers. A process-wide lock is intentional: audit logs can
// be repository-local or global, and keeping one lock avoids a race between an
// append and the atomic rename performed by trimming.
var fifoMu sync.Mutex

const (
	// DefaultMaxLogEntries is the default bounded FIFO entry retention limit.
	DefaultMaxLogEntries = 5000
	// DefaultFIFOMaxBytes is the default bounded FIFO byte retention limit (2 MiB).
	DefaultFIFOMaxBytes = int64(2 * 1024 * 1024)
)

// TrimFIFO retains the newest valid JSONL entries in chronological order that fit
// within both maxEntries and maxBytes, skipping malformed lines gracefully and
// replacing logPath atomically with mode 0o600.
func TrimFIFO(logPath string, maxEntries int, maxBytes int64) error {
	fifoMu.Lock()
	defer fifoMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	unlock, err := acquireFIFOLock(logPath)
	if err != nil {
		return err
	}
	defer unlock()
	return trimFIFO(logPath, maxEntries, maxBytes)
}

// withFIFOLock serializes an append and its optional atomic trim across
// independent mya processes as well as goroutines in one process. The
// platform helper owns the descriptor/handle lock, so the critical section
// covers the append and the atomic rename together.
func withFIFOLock(logPath string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	unlock, err := acquireFIFOLock(logPath)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func trimFIFO(logPath string, maxEntries int, maxBytes int64) error {
	if maxEntries <= 0 && maxBytes <= 0 {
		return nil
	}
	f, err := os.Open(logPath)
	if err != nil {
		return err
	}

	var validLines [][]byte
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var probe Entry
			if json.Unmarshal(trimmed, &probe) == nil {
				copied := make([]byte, len(trimmed))
				copy(copied, trimmed)
				validLines = append(validLines, copied)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			_ = f.Close()
			return readErr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}

	var keptReversed [][]byte
	var totalBytes int64
	for i := len(validLines) - 1; i >= 0; i-- {
		if maxEntries > 0 && len(keptReversed) >= maxEntries {
			break
		}
		lineSize := int64(len(validLines[i]) + 1)
		if maxBytes > 0 && totalBytes+lineSize > maxBytes {
			break
		}
		keptReversed = append(keptReversed, validLines[i])
		totalBytes += lineSize
	}

	tmp, err := os.CreateTemp(filepath.Dir(logPath), ".audit-fifo-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	for i := len(keptReversed) - 1; i >= 0; i-- {
		if _, err := tmp.Write(keptReversed[i]); err != nil {
			_ = tmp.Close()
			return err
		}
		if _, err := tmp.Write([]byte{'\n'}); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, logPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func loadRepoFIFOLimits(repoRoot string) (maxEntries int, maxBytes int64, configured bool) {
	maxEntries = DefaultMaxLogEntries
	maxBytes = DefaultFIFOMaxBytes

	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		return maxEntries, maxBytes, false
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".mya.json"))
	if err != nil {
		return maxEntries, maxBytes, false
	}
	var cfg struct {
		AuditMaxEntries *int   `json:"audit_max_entries,omitempty"`
		AuditMaxBytes   *int64 `json:"audit_max_bytes,omitempty"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return maxEntries, maxBytes, false
	}
	if cfg.AuditMaxEntries != nil && *cfg.AuditMaxEntries > 0 {
		maxEntries = *cfg.AuditMaxEntries
		configured = true
	}
	if cfg.AuditMaxBytes != nil && *cfg.AuditMaxBytes > 0 {
		maxBytes = *cfg.AuditMaxBytes
		configured = true
	}
	return maxEntries, maxBytes, configured
}
