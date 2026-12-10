package contract

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validPlanMarkdown = `# Implementation Plan - Issue #100

## Target Files & Dependencies
- Target Files: src/service/auth.ts, tests/features/test_auth.ts
- Depends On: None

## Interface Contract
- **Signatures**:
  ` + "`authenticate(credentials: UserCredentials): Promise<AuthToken>`" + `
  ` + "`validateSession(token: AuthToken): SessionPayload`" + `
- **Types & Interfaces**:
  ` + "```typescript" + `
  interface UserCredentials { username: string; passwordHash: string; }
  type AuthToken = string;
  interface SessionPayload { userId: string; roles: string[]; expiresAt: number; }
  ` + "```" + `
- **Inputs**:
  - ` + "`credentials`" + `: objeto válido com username (min 3 chars) e hash sha256
  - ` + "`token`" + `: string JWT não vazia
- **Outputs**:
  - ` + "`authenticate`" + `: retorna ` + "`AuthToken`" + ` JWT assinado
  - ` + "`validateSession`" + `: retorna payload decodificado
- **Errors**:
  - ` + "`InvalidCredentialsError`" + `: lançado quando credenciais não conferem
  - ` + "`ExpiredSessionError`" + `: lançado quando token ultrapassa expiresAt

## Passo a Passo de Implementação
1. Passo 1
2. Passo 2
`

// =============================================================================
// Happy Path Tests
// =============================================================================

func TestValidateInterfaceContract_HappyPath_StandardMarkdown(t *testing.T) {
	res := ValidateInterfaceContract(validPlanMarkdown)
	if !res.Valid {
		t.Fatalf("expected valid contract, got errors: %v", res.Errors)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("expected zero errors, got %d: %v", len(res.Errors), res.Errors)
	}
}

func TestValidateInterfaceContract_HappyPath_PortugueseAliasesAndSubheadings(t *testing.T) {
	plan := "# Plano\n\n## Contrato - Interface Contract (v2)\n" +
		"### Assinaturas\n" +
		"func Process(id string) (Result, error)\n\n" +
		"### Tipagens\n" +
		"type Result struct { OK bool }\n\n" +
		"### Parâmetros\n" +
		"id: string UUID v4 não vazia\n\n" +
		"### Retornos\n" +
		"Result preenchido com OK=true\n\n" +
		"### Exceções\n" +
		"ErrInvalidID quando id não for UUID válido\n"

	res := ValidateInterfaceContract(plan)
	if !res.Valid {
		t.Fatalf("expected valid Portuguese/subheading contract, got errors: %v", res.Errors)
	}
}

func TestValidateInterfaceContract_HappyPath_CRLFLineEndings(t *testing.T) {
	crlfPlan := strings.ReplaceAll(validPlanMarkdown, "\n", "\r\n")
	res := ValidateInterfaceContract(crlfPlan)
	if !res.Valid {
		t.Fatalf("expected valid CRLF contract, got errors: %v", res.Errors)
	}
}

func TestExtractInterfaceContractSection_HappyPath_StopsAtNextH1OrH2(t *testing.T) {
	doc := "# Title\n## Interface Contract\nbody line 1\n### Subheading\nbody line 2\n## Next Section\nignored\n"
	section, ok := ExtractInterfaceContractSection(doc)
	if !ok {
		t.Fatal("expected section to be found")
	}
	if !strings.Contains(section, "body line 1") || !strings.Contains(section, "body line 2") {
		t.Fatalf("expected body lines inside section, got: %q", section)
	}
	if strings.Contains(section, "ignored") {
		t.Fatalf("expected next section to be excluded, got: %q", section)
	}
}

func TestExtractInterfaceContractSection_HappyPath_ToEndOfFile(t *testing.T) {
	doc := "## Interface Contract\n- **Signatures**: `run(): void`\n"
	section, ok := ExtractInterfaceContractSection(doc)
	if !ok {
		t.Fatal("expected section to be found")
	}
	if !strings.Contains(section, "run(): void") {
		t.Fatalf("unexpected section content: %q", section)
	}
}

func TestRunCLI_HappyPath_FileAndStdin(t *testing.T) {
	tmpDir := t.TempDir()
	planPath := filepath.Join(tmpDir, "valid_plan.md")
	if err := os.WriteFile(planPath, []byte(validPlanMarkdown), 0o600); err != nil {
		t.Fatalf("failed to write temp plan: %v", err)
	}

	t.Run("from file argument", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{planPath}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "✅ [INTERFACE_CONTRACT_VALID]") {
			t.Fatalf("expected valid tag on stdout, got %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
	})

	t.Run("from implicit stdin", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(nil, strings.NewReader(validPlanMarkdown), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "✅ [INTERFACE_CONTRACT_VALID]") {
			t.Fatalf("expected valid tag on stdout, got %q", stdout.String())
		}
	})

	t.Run("from dash stdin", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{"-"}, strings.NewReader(validPlanMarkdown), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "✅ [INTERFACE_CONTRACT_VALID]") {
			t.Fatalf("expected valid tag on stdout, got %q", stdout.String())
		}
	})

	t.Run("help flag", func(t *testing.T) {
		for _, flag := range []string{"-h", "--help"} {
			var stdout, stderr bytes.Buffer
			code := RunCLI([]string{flag}, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("flag %s: expected exit 0, got %d", flag, code)
			}
			if !strings.Contains(stdout.String(), "Usage: aidd validate-interface-contract") {
				t.Fatalf("flag %s: unexpected help output: %q", flag, stdout.String())
			}
		}
	})
}

// =============================================================================
// Edge Cases & Failure Modes
// =============================================================================

func TestValidateInterfaceContract_EdgeCases_EmptyAndMissingSection(t *testing.T) {
	t.Run("empty content", func(t *testing.T) {
		res := ValidateInterfaceContract("   \n\t  ")
		if res.Valid {
			t.Fatal("expected empty content to fail")
		}
		if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "vazio") {
			t.Fatalf("unexpected errors: %v", res.Errors)
		}
	})

	t.Run("missing section", func(t *testing.T) {
		res := ValidateInterfaceContract("# Plan\n\n## Steps\n1. Do work\n")
		if res.Valid {
			t.Fatal("expected missing section to fail")
		}
		joined := strings.Join(res.Errors, "\n")
		if !strings.Contains(joined, "Seção '## Interface Contract' ausente") {
			t.Fatalf("unexpected errors: %v", res.Errors)
		}
	})

	t.Run("empty section", func(t *testing.T) {
		res := ValidateInterfaceContract("# Plan\n\n## Interface Contract\n\n## Steps\n1. Do work\n")
		if res.Valid {
			t.Fatal("expected empty section to fail")
		}
		if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "está vazia") {
			t.Fatalf("unexpected errors: %v", res.Errors)
		}
	})
}

func TestValidateInterfaceContract_EdgeCases_MissingAndEmptyPillars(t *testing.T) {
	t.Run("missing Signatures and Errors", func(t *testing.T) {
		plan := "## Interface Contract\n" +
			"- **Types & Interfaces**: `type ID string`\n" +
			"- **Inputs**: `id: ID`\n" +
			"- **Outputs**: `bool`\n"

		res := ValidateInterfaceContract(plan)
		if res.Valid {
			t.Fatal("expected missing pillars to fail")
		}
		joined := strings.Join(res.Errors, "\n")
		if !strings.Contains(joined, "'Signatures'") {
			t.Fatalf("expected Signatures error, got: %v", res.Errors)
		}
		if !strings.Contains(joined, "'Errors'") {
			t.Fatalf("expected Errors error, got: %v", res.Errors)
		}
	})

	t.Run("empty pillar body", func(t *testing.T) {
		plan := "## Interface Contract\n" +
			"- **Signatures**: \n" +
			"- **Types & Interfaces**: `type ID string`\n" +
			"- **Inputs**: `id: ID`\n" +
			"- **Outputs**: `bool`\n" +
			"- **Errors**: `ErrNotFound`\n"

		res := ValidateInterfaceContract(plan)
		if res.Valid {
			t.Fatal("expected empty pillar to fail")
		}
		joined := strings.Join(res.Errors, "\n")
		if !strings.Contains(joined, "Pilar 'Signatures' está sem conteúdo") {
			t.Fatalf("unexpected errors: %v", res.Errors)
		}
	})
}

func TestValidateInterfaceContract_EdgeCases_AmbiguousAndSpeculativePatterns(t *testing.T) {
	t.Run("placeholders in pillars", func(t *testing.T) {
		plan := "## Interface Contract\n" +
			"- **Signatures**: TODO\n" +
			"- **Types & Interfaces**: TBD\n" +
			"- **Inputs**: a definir\n" +
			"- **Outputs**: any\n" +
			"- **Errors**: none\n"

		res := ValidateInterfaceContract(plan)
		if res.Valid {
			t.Fatal("expected placeholder plan to fail")
		}
		if len(res.Errors) != 5 {
			t.Fatalf("expected 5 pillar errors, got %d: %v", len(res.Errors), res.Errors)
		}
		for _, errMsg := range res.Errors {
			if !strings.Contains(errMsg, "placeholder ou especulação ambígua") {
				t.Fatalf("unexpected error message: %q", errMsg)
			}
		}
	})

	t.Run("speculative wording with long text truncation", func(t *testing.T) {
		longSpec := "supõe-se que o serviço remoto sempre responda em menos de 10ms com payload UTF-8 íntegro e sem falhas de rede"
		plan := "## Interface Contract\n" +
			"- **Signatures**: `fetchData(id: string): Data`\n" +
			"- **Types & Interfaces**: `type Data struct { Val string }`\n" +
			"- **Inputs**: " + longSpec + "\n" +
			"- **Outputs**: `Data`\n" +
			"- **Errors**: nenhum erro esperado obviamente\n"

		res := ValidateInterfaceContract(plan)
		if res.Valid {
			t.Fatal("expected speculative plan to fail")
		}
		if len(res.Errors) != 2 {
			t.Fatalf("expected 2 errors (Inputs and Errors), got %d: %v", len(res.Errors), res.Errors)
		}
	})
}

func TestExtractPillarText_EdgeCases(t *testing.T) {
	if _, ok := ExtractPillarText("anything", nil); ok {
		t.Fatal("expected false when patterns slice is empty")
	}
	if _, ok := ExtractPillarText("anything", []string{"[invalid-regex"}); ok {
		t.Fatal("expected false when pattern regex is invalid")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated read error")
}

func TestRunCLI_EdgeCases_ErrorsAndFlags(t *testing.T) {
	t.Run("nonexistent file", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{"/path/that/does/not/exist/plan.md"}, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "❌ [INTERFACE_CONTRACT_ERROR] Arquivo alvo '/path/that/does/not/exist/plan.md' não encontrado.") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("directory instead of file triggers read error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{t.TempDir()}, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "Falha ao ler arquivo alvo") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("unknown flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{"--unknown"}, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "Flag desconhecida") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("extra positional argument", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI([]string{"a.md", "b.md"}, nil, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "Argumento extra inesperado") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("empty stdin emits error banner", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(nil, strings.NewReader(""), &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "❌ [INTERFACE_CONTRACT_ERROR]") ||
			!strings.Contains(stderr.String(), "🚨 [INTERFACE_CONTRACT_ERROR]") {
			t.Fatalf("expected both error tags on stderr, got: %q", stderr.String())
		}
	})

	t.Run("stdin read error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunCLI(nil, failingReader{}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d", code)
		}
		if !strings.Contains(stderr.String(), "Falha ao ler stdin") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("nil writers do not panic", func(t *testing.T) {
		code := RunCLI(nil, strings.NewReader(validPlanMarkdown), nil, nil)
		if code != 0 {
			t.Fatalf("expected exit 0 with nil writers, got %d", code)
		}
	})
}
