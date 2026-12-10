package contract

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// PillarSpec defines a mandatory Interface Contract pillar and its matching keyword patterns.
type PillarSpec struct {
	Name     string
	Patterns []string
}

// ValidationResult holds the deterministic outcome of validating an Interface Contract.
type ValidationResult struct {
	Valid  bool
	Errors []string
}

// RequiredPillars enumerates the 5 mandatory Interface Contract pillars in canonical order.
var RequiredPillars = []PillarSpec{
	{
		Name:     "Signatures",
		Patterns: []string{`signatures?`, `assinaturas?`},
	},
	{
		Name:     "Types & Interfaces",
		Patterns: []string{`types?\s*(?:&|e)?\s*interfaces?`, `interfaces?`, `tipagens?`, `tipos?`, `structs?`},
	},
	{
		Name:     "Inputs",
		Patterns: []string{`inputs?`, `entradas?`, `par[âa]metros?`},
	},
	{
		Name:     "Outputs",
		Patterns: []string{`outputs?`, `sa[íi]das?`, `retornos?`},
	},
	{
		Name:     "Errors",
		Patterns: []string{`errors?`, `erros?`, `exce[çc][õo]es?`, `failure\s+modes?`},
	},
}

var (
	allPillarKeywords = buildAllPillarKeywords()
	sectionHeaderRe   = regexp.MustCompile(`(?mi)^##+[ \t]+.*Interface[ \t]+Contract.*$`)
	nextHeaderRe      = regexp.MustCompile(`(?m)^##?[ \t]+[^#].*$`)
	combinedDelimRe   = regexp.MustCompile(
		`(?im)(?:^|\n)\s*[-*#\s]*\b(?:` + strings.Join(allPillarKeywords, "|") + `)\b[-*#\s]*[:\-]` +
			`|^[ \t]*###+[ \t]+(?:` + strings.Join(allPillarKeywords, "|") + `)[ \t]*$`,
	)
	ambiguousPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^[\s*\-.:` + "`" + `]*(todo|tbd|a\s+definir|em\s+breve|n/a|na|none|nenhum|indefinido|qualquer|any|placeholder)[\s*\-.:` + "`" + `]*$`),
		regexp.MustCompile(`(?i)(supõe-se|presume-se|obviamente|deve\s+funcionar|assumindo\s+que)`),
	}
)

func buildAllPillarKeywords() []string {
	var all []string
	for _, p := range RequiredPillars {
		all = append(all, p.Patterns...)
	}
	return all
}

// ExtractInterfaceContractSection extracts the markdown body under the "## Interface Contract" heading.
func ExtractInterfaceContractSection(text string) (string, bool) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	loc := sectionHeaderRe.FindStringIndex(normalized)
	if loc == nil {
		return "", false
	}

	rest := normalized[loc[1]:]
	nextLoc := nextHeaderRe.FindStringIndex(rest)
	if nextLoc != nil {
		return rest[:nextLoc[0]], true
	}
	return rest, true
}

// ExtractPillarText isolates the content belonging to a specific pillar within the contract section.
func ExtractPillarText(section string, patterns []string) (string, bool) {
	if len(patterns) == 0 {
		return "", false
	}

	normalized := strings.ReplaceAll(section, "\r\n", "\n")
	patStr := strings.Join(patterns, "|")

	startRe, err := regexp.Compile(`(?i)(?:^|\n)\s*[-*#\s]*\b(?:` + patStr + `)\b[-*#\s]*[:\-][ \t]*(.*)`)
	if err != nil {
		return "", false
	}

	var startIdx int
	var inlineVal string

	if loc := startRe.FindStringSubmatchIndex(normalized); loc != nil {
		startIdx = loc[1]
		inlineVal = strings.TrimSpace(normalized[loc[2]:loc[3]])
	} else {
		headerRe, err := regexp.Compile(`(?mi)^[ \t]*###+[ \t]+(?:` + patStr + `)[ \t]*$`)
		if err != nil {
			return "", false
		}
		hLoc := headerRe.FindStringIndex(normalized)
		if hLoc == nil {
			return "", false
		}
		startIdx = hLoc[1]
		inlineVal = ""
	}

	remaining := normalized[startIdx:]
	var block string
	if nextLoc := combinedDelimRe.FindStringIndex(remaining); nextLoc != nil {
		block = strings.TrimSpace(remaining[:nextLoc[0]])
	} else {
		block = strings.TrimSpace(remaining)
	}

	fullText := strings.TrimSpace(inlineVal + "\n" + block)
	return fullText, true
}

// ValidateInterfaceContract validates a plan document against the AIDD Interface Contract Gate.
func ValidateInterfaceContract(content string) ValidationResult {
	if strings.TrimSpace(content) == "" {
		return ValidationResult{
			Valid:  false,
			Errors: []string{"Arquivo ou conteúdo está vazio."},
		}
	}

	section, found := ExtractInterfaceContractSection(content)
	if !found {
		return ValidationResult{
			Valid: false,
			Errors: []string{
				"Seção '## Interface Contract' ausente no plano.",
				"O contrato de interface tipado é obrigatório para que QA e Coder operem simultaneamente.",
			},
		}
	}

	if strings.TrimSpace(section) == "" {
		return ValidationResult{
			Valid:  false,
			Errors: []string{"A seção '## Interface Contract' está vazia."},
		}
	}

	var errs []string
	for _, pillar := range RequiredPillars {
		valText, ok := ExtractPillarText(section, pillar.Patterns)
		if !ok {
			errs = append(errs, fmt.Sprintf("Pilar obrigatório ausente no Interface Contract: '%s'.", pillar.Name))
			continue
		}

		if valText == "" {
			errs = append(errs, fmt.Sprintf("Pilar '%s' está sem conteúdo ou definição técnica.", pillar.Name))
			continue
		}

		for _, ambRe := range ambiguousPatterns {
			if ambRe.MatchString(valText) {
				errs = append(errs, fmt.Sprintf(
					"Pilar '%s' contém placeholder ou especulação ambígua ('%s...'). Assinaturas e tipagens devem ser estritamente tipadas e concretas.",
					pillar.Name,
					truncateRunes(valText, 60),
				))
				break
			}
		}
	}

	return ValidationResult{
		Valid:  len(errs) == 0,
		Errors: errs,
	}
}

// RunCLI executes the validate-interface-contract command-line interface.
func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	var filePath string
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			printCLIUsage(stdout)
			return 0
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] Flag desconhecida: '%s'. Use --help para ver o uso.\n", arg)
			return 1
		}
		if filePath != "" {
			fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] Argumento extra inesperado: '%s'. Informe no máximo um arquivo.\n", arg)
			return 1
		}
		filePath = arg
	}

	var content string
	if filePath != "" && filePath != "-" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] Arquivo alvo '%s' não encontrado.\n", filePath)
				return 1
			}
			fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] Falha ao ler arquivo alvo '%s': %v\n", filePath, err)
			return 1
		}
		content = string(data)
	} else if stdin != nil {
		data, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] Falha ao ler stdin: %v\n", err)
			return 1
		}
		content = string(data)
	}

	res := ValidateInterfaceContract(content)
	if !res.Valid {
		for _, errMsg := range res.Errors {
			fmt.Fprintf(stderr, "❌ [INTERFACE_CONTRACT_ERROR] %s\n", errMsg)
		}
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "🚨 [INTERFACE_CONTRACT_ERROR] Validação falhou: Interface Contract ausente, incompleto ou ambíguo.")
		fmt.Fprintln(stderr, "   O planejamento foi REJEITADO. Concretize assinaturas, tipagens, inputs, outputs e erros.")
		return 1
	}

	fmt.Fprintln(stdout, "✅ [INTERFACE_CONTRACT_VALID] Interface Contract padronizado e aprovado com sucesso.")
	fmt.Fprintln(stdout, "   Símbolos, tipagens, inputs, outputs e erros estão formalmente definidos para QA e Coder.")
	return 0
}

func printCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: aidd validate-interface-contract [file|-]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Portão determinístico de validação estrita do Interface Contract (AIDD).")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Arguments:")
	fmt.Fprintln(w, "  file        Caminho do arquivo contendo o plano (ex: implementation_plan.md). Se omitido ou '-', lê de stdin.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Options:")
	fmt.Fprintln(w, "  -h, --help  Exibe esta mensagem de ajuda e retorna 0.")
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
