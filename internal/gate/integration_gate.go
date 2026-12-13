package gate

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VitorJacom/my-agents/internal/contract"
)

// GateStatus represents the deterministic outcome of a Join Point evaluation.
type GateStatus string

const (
	StatusApproved                  GateStatus = "APPROVED"
	StatusReconcileRequired         GateStatus = "RECONCILE_REQUIRED"
	StatusFailedContractIntegration GateStatus = "FAILED_CONTRACT_INTEGRATION"
	StatusAntiFraudViolation        GateStatus = "ANTI_FRAUD_VIOLATION"
)

// ErrInvalidEvaluationInput is returned when evaluation parameters violate domain bounds.
var ErrInvalidEvaluationInput = errors.New("invalid evaluation input")

// JSONFloat formats floating-point values in JSON while preserving a trailing ".0"
// for whole numbers (e.g., 88.0) to maintain strict parity with Python JSON serialization.
type JSONFloat float64

// MarshalJSON serializes JSONFloat preserving ".0" for integer values.
func (f JSONFloat) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("json: unsupported float value: %v", v)
	}
	if v == 0 {
		v = 0
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return []byte(s), nil
}

// EvaluationInput defines the parameters for a Join Point evaluation.
type EvaluationInput struct {
	TestExitCode  int
	Iteration     int
	MaxIterations int
	Coverage      *float64
	MinCoverage   float64
}

// JoinPointResult represents the structured verdict of the Contract Integration Gate.
type JoinPointResult struct {
	Status        GateStatus `json:"status"`
	Iteration     int        `json:"iteration"`
	MaxIterations int        `json:"max_iterations"`
	TestExitCode  int        `json:"test_exit_code"`
	Coverage      *JSONFloat `json:"coverage"`
	MinCoverage   JSONFloat  `json:"min_coverage"`
	Message       string     `json:"message"`
	Log           string     `json:"log,omitempty"`
}

type errorPayload struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

var canonicalPathRe = regexp.MustCompile(`(?:^|/)(src/.*|tests/.*|internal/.*|cmd/.*)$`)

// EvaluateJoinPoint evaluates the Join Point state considering test exit code,
// reconciliation iteration count, and measured code coverage.
func EvaluateJoinPoint(input EvaluationInput) (JoinPointResult, error) {
	if input.Iteration < 1 {
		return JoinPointResult{}, fmt.Errorf("%w: O número da iteração deve ser um inteiro maior ou igual a 1.", ErrInvalidEvaluationInput)
	}
	if input.MaxIterations < 1 {
		return JoinPointResult{}, fmt.Errorf("%w: O número máximo de iterações deve ser maior ou igual a 1.", ErrInvalidEvaluationInput)
	}
	if input.Coverage != nil && (*input.Coverage < 0.0 || *input.Coverage > 100.0 || math.IsNaN(*input.Coverage)) {
		return JoinPointResult{}, fmt.Errorf("%w: A cobertura deve ser um valor percentual entre 0.0 e 100.0.", ErrInvalidEvaluationInput)
	}
	if input.MinCoverage < 0.0 || input.MinCoverage > 100.0 || math.IsNaN(input.MinCoverage) {
		return JoinPointResult{}, fmt.Errorf("%w: A cobertura mínima deve ser um valor percentual entre 0.0 e 100.0.", ErrInvalidEvaluationInput)
	}

	var covPtr *JSONFloat
	if input.Coverage != nil {
		c := JSONFloat(*input.Coverage)
		covPtr = &c
	}

	testsPassed := input.TestExitCode == 0
	coveragePassed := input.Coverage == nil || *input.Coverage >= input.MinCoverage

	if testsPassed && coveragePassed {
		covInfo := ""
		if input.Coverage != nil {
			covInfo = fmt.Sprintf(" e cobertura de %.1f%% >= %.1f%%", *input.Coverage, input.MinCoverage)
		}
		return JoinPointResult{
			Status:        StatusApproved,
			Iteration:     input.Iteration,
			MaxIterations: input.MaxIterations,
			TestExitCode:  input.TestExitCode,
			Coverage:      covPtr,
			MinCoverage:   JSONFloat(input.MinCoverage),
			Message:       fmt.Sprintf("Suíte 100%% GREEN (Exit code 0)%s. Avanço autorizado para o próximo portão.", covInfo),
		}, nil
	}

	var motivo string
	if !testsPassed && !coveragePassed {
		motivo = fmt.Sprintf("falha na suíte (exit code %d) e cobertura insuficiente (%.1f%% < %.1f%%)", input.TestExitCode, *input.Coverage, input.MinCoverage)
	} else if !testsPassed {
		if input.TestExitCode == 124 {
			motivo = "timeout na execução da suíte de testes (comando excedeu o tempo limite, exit code 124)"
		} else {
			motivo = fmt.Sprintf("falha na suíte de testes (exit code %d)", input.TestExitCode)
		}
	} else {
		motivo = fmt.Sprintf("cobertura de código insuficiente (%.1f%% < %.1f%%)", *input.Coverage, input.MinCoverage)
	}

	if input.Iteration > input.MaxIterations {
		return JoinPointResult{
			Status:        StatusFailedContractIntegration,
			Iteration:     input.Iteration,
			MaxIterations: input.MaxIterations,
			TestExitCode:  input.TestExitCode,
			Coverage:      covPtr,
			MinCoverage:   JSONFloat(input.MinCoverage),
			Message:       fmt.Sprintf("Circuit breaker acionado: limite de %d iterações esgotado por %s.", input.MaxIterations, motivo),
		}, nil
	}

	return JoinPointResult{
		Status:        StatusReconcileRequired,
		Iteration:     input.Iteration,
		MaxIterations: input.MaxIterations,
		TestExitCode:  input.TestExitCode,
		Coverage:      covPtr,
		MinCoverage:   JSONFloat(input.MinCoverage),
		Message:       fmt.Sprintf("Discrepâncias detectadas no Join Point (%s) na tentativa %d de %d. Reconciliação requerida com coder em src/.", motivo, input.Iteration, input.MaxIterations),
	}, nil
}

// NormalizeCanonicalPath strips leading whitespace and extracts the canonical
// src/, tests/, internal/, or cmd/ suffix even from absolute paths or paths with parent directories.
func NormalizeCanonicalPath(path string) string {
	p := strings.TrimSpace(path)
	if match := canonicalPathRe.FindStringSubmatch(p); len(match) > 1 {
		return match[1]
	}
	return strings.TrimLeft(p, "./")
}

// VerifyPersonaConfinement enforces anti-fraud scope boundaries:
//   - qa-engineer cannot modify production files (src/, non-test internal/ or cmd/) or tests/core/
//   - coder cannot modify tests/ or any test files (*_test.go, *.test.*, *.spec.*, /__tests__/)
func VerifyPersonaConfinement(qaFiles []string, coderFiles []string) (bool, string) {
	var violations []string

	for _, path := range qaFiles {
		clean := NormalizeCanonicalPath(path)
		if strings.HasPrefix(clean, "src/") {
			violations = append(violations, fmt.Sprintf("qa-engineer modificou arquivo de produção proibido: '%s'", clean))
		} else if strings.HasPrefix(clean, "tests/core/") {
			violations = append(violations, fmt.Sprintf("qa-engineer violou a Golden Rule em tests/core/: '%s'", clean))
		} else if (strings.HasPrefix(clean, "internal/") || strings.HasPrefix(clean, "cmd/")) && !isTestFile(clean) {
			violations = append(violations, fmt.Sprintf("qa-engineer modificou arquivo de produção proibido: '%s'", clean))
		}
	}

	for _, path := range coderFiles {
		clean := NormalizeCanonicalPath(path)
		if strings.HasPrefix(clean, "tests/") {
			violations = append(violations, fmt.Sprintf("coder violou a Trava Anti-Fraude ao modificar arquivo em tests/: '%s'", clean))
		} else if isTestFile(clean) {
			violations = append(violations, fmt.Sprintf("coder violou a Trava Anti-Fraude ao modificar arquivo de teste: '%s'", clean))
		}
	}

	if len(violations) > 0 {
		return false, strings.Join(violations, " | ")
	}
	return true, "Confinamento de escopo validado com sucesso (zero violação anti-fraude)."
}

// RunTestCommand executes cmd via the platform shell with a strict timeout.
// On timeout, the command (and process group on Unix) is terminated and (124, "TIMEOUT: ...") is returned.
func RunTestCommand(ctx context.Context, cmd string, timeout time.Duration) (int, string) {
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	c := newTestCommand(runCtx, cmd)

	out, err := c.CombinedOutput()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		output := strings.TrimSpace(string(out))
		msg := fmt.Sprintf("TIMEOUT: Comando de teste '%s' excedeu o limite rígido de %.1fs sem concluir (fail-fast).", cmd, timeout.Seconds())
		if output != "" {
			return 124, output + "\n" + msg
		}
		return 124, msg
	}

	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), string(out)
		}
		return 127, fmt.Sprintf("Erro catastrófico ao invocar o comando de teste '%s': %v", cmd, err)
	}

	return 0, string(out)
}

type optionalInt struct {
	set bool
	val int
}

func (o *optionalInt) String() string {
	if !o.set {
		return ""
	}
	return strconv.Itoa(o.val)
}

func (o *optionalInt) Set(s string) error {
	v, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	o.val = v
	o.set = true
	return nil
}

type optionalFloat64 struct {
	set bool
	val float64
}

func (o *optionalFloat64) String() string {
	if !o.set {
		return ""
	}
	return strconv.FormatFloat(o.val, 'f', -1, 64)
}

func (o *optionalFloat64) Set(s string) error {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	o.val = v
	o.set = true
	return nil
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func printCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: aidd contract-integration-gate [options]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Portão determinístico de integração do contrato (Join Point) - AIDD")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "options:")
	fmt.Fprintln(w, "  -h, --help                 Mostra esta mensagem de ajuda e encerra")
	fmt.Fprintln(w, "  --test-cmd string          Comando para executar a suíte de testes (obrigatório se --test-exit-code não for fornecido)")
	fmt.Fprintln(w, "  --test-timeout float       Timeout rígido em segundos para o comando de teste (default: 60s)")
	fmt.Fprintln(w, "  --test-exit-code int       Código de saída simulado ou pré-executado")
	fmt.Fprintln(w, "  --iteration int            Número da iteração ativa de reconciliação (>= 1) (default: 1)")
	fmt.Fprintln(w, "  --max-iterations int       Teto máximo de iterações permitidas (default: 2)")
	fmt.Fprintln(w, "  --coverage float           Percentual de cobertura de código aferido")
	fmt.Fprintln(w, "  --min-coverage float       Cobertura mínima exigida em % (default: 85.0)")
	fmt.Fprintln(w, "  --qa-files string          Lista separada por vírgulas de arquivos tocados pelo QA")
	fmt.Fprintln(w, "  --coder-files string       Lista separada por vírgulas de arquivos tocados pelo Coder")
	fmt.Fprintln(w, "  --json                     Emite resultado em formato JSON")
}

// RunCLI parses CLI flags and executes the Contract Integration Gate workflow,
// returning deterministic exit codes: 0 (APPROVED), 1 (RECONCILE_REQUIRED / error),
// 2 (FAILED_CONTRACT_INTEGRATION), or 3 (ANTI_FRAUD_VIOLATION).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("contract-integration-gate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		testCmd       string
		testTimeout   float64
		testExitCode  optionalInt
		iteration     int
		maxIterations int
		coverage      optionalFloat64
		minCoverage   float64
		qaFiles       string
		coderFiles    string
		contractPath  string
		repoDir       string
		baseRef       string
		hygieneOnly   bool
		skipHygiene   bool
		jsonOutput    bool
	)

	fs.StringVar(&testCmd, "test-cmd", "", "Comando para executar a suíte de testes")
	fs.Float64Var(&testTimeout, "test-timeout", 60.0, "Timeout rígido em segundos para o comando de teste (default: 60s)")
	fs.Var(&testExitCode, "test-exit-code", "Código de saída simulado ou pré-executado")
	fs.IntVar(&iteration, "iteration", 1, "Número da iteração ativa de reconciliação (>= 1)")
	fs.IntVar(&maxIterations, "max-iterations", 2, "Teto máximo de iterações permitidas (default: 2)")
	fs.Var(&coverage, "coverage", "Percentual de cobertura de código aferido")
	fs.Float64Var(&minCoverage, "min-coverage", 85.0, "Cobertura mínima exigida em % (default: 85.0)")
	fs.StringVar(&qaFiles, "qa-files", "", "Lista separada por vírgulas de arquivos tocados pelo QA")
	fs.StringVar(&coderFiles, "coder-files", "", "Lista separada por vírgulas de arquivos tocados pelo Coder")
	fs.StringVar(&contractPath, "contract", "", "Caminho para o contrato JSON da tarefa (target_files, replaces, allowed_naming_exceptions)")
	fs.StringVar(&repoDir, "repo", ".", "Diretório do repositório/worktree para validação de higiene")
	fs.StringVar(&baseRef, "base-ref", "", "Ref Git base para diff de higiene (ex: main ou HEAD)")
	fs.BoolVar(&hygieneOnly, "hygiene-only", false, "Executa apenas as 4 etapas de higiene estática sem rodar a suíte de testes")
	fs.BoolVar(&skipHygiene, "skip-hygiene", false, "Ignora explicitamente a verificação de higiene estática")
	fs.BoolVar(&jsonOutput, "json", false, "Emite resultado em formato JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCLIUsage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "❌ [JOIN_POINT: ERROR] %v\n", err)
		return 1
	}

	// Validate timeout parameter
	if testTimeout <= 0 || math.IsNaN(testTimeout) || math.IsInf(testTimeout, 0) {
		msg := "O valor de --test-timeout deve ser um número positivo maior que zero."
		if jsonOutput {
			writeJSON(stdout, errorPayload{Status: "ERROR", Message: msg})
		} else {
			fmt.Fprintf(stderr, "❌ [JOIN_POINT: ERROR] %s\n", msg)
		}
		return 1
	}

	// 0. Static hygiene check (fail-fast before running heavy test suites)
	runHygiene := hygieneOnly || (!skipHygiene && (strings.TrimSpace(contractPath) != "" || strings.TrimSpace(baseRef) != ""))
	if runHygiene {
		var tc contract.TaskContract
		if strings.TrimSpace(contractPath) != "" {
			loaded, err := contract.LoadTaskContract(contractPath)
			if err != nil {
				if jsonOutput {
					writeJSON(stdout, errorPayload{Status: "ERROR", Message: err.Error()})
				} else {
					fmt.Fprintf(stderr, "❌ [HYGIENE_GATE: ERROR] %v\n", err)
				}
				return 1
			}
			tc = loaded
		}

		hygieneReport, err := CheckHygiene(ctx, HygieneRequest{
			RepoDir:       repoDir,
			BaseRef:       baseRef,
			Contract:      tc,
			StrictOrphans: true,
		})
		if err != nil {
			if jsonOutput {
				writeJSON(stdout, errorPayload{Status: "ERROR", Message: err.Error()})
			} else {
				fmt.Fprintf(stderr, "❌ [HYGIENE_GATE: ERROR] %v\n", err)
			}
			return 1
		}

		if !hygieneReport.Passed {
			if jsonOutput {
				writeJSON(stdout, hygieneReport)
			} else {
				fmt.Fprint(stderr, FormatHygieneReport(hygieneReport))
			}
			return 1
		}

		if hygieneOnly {
			if jsonOutput {
				writeJSON(stdout, hygieneReport)
			} else {
				fmt.Fprint(stdout, FormatHygieneReport(hygieneReport))
			}
			return 0
		}
	}

	// 1. Scope confinement validation (Anti-Fraud)
	qaList := splitCSV(qaFiles)
	coderList := splitCSV(coderFiles)

	if len(qaList) > 0 || len(coderList) > 0 {
		confinementOK, confinementMsg := VerifyPersonaConfinement(qaList, coderList)
		if !confinementOK {
			if jsonOutput {
				exitVal := -1
				if testExitCode.set {
					exitVal = testExitCode.val
				}
				var covPtr *JSONFloat
				if coverage.set {
					c := JSONFloat(coverage.val)
					covPtr = &c
				}
				writeJSON(stdout, JoinPointResult{
					Status:        StatusAntiFraudViolation,
					Iteration:     iteration,
					MaxIterations: maxIterations,
					TestExitCode:  exitVal,
					Coverage:      covPtr,
					MinCoverage:   JSONFloat(minCoverage),
					Message:       confinementMsg,
				})
			} else {
				fmt.Fprintf(stdout, "🚨 [JOIN_POINT: ANTI_FRAUD_VIOLATION] %s\n", confinementMsg)
			}
			return 3
		}
	}

	// 2. Obtain test execution result (no silent heavy fallback allowed)
	var exitCode int
	var outputLog string

	if testExitCode.set {
		exitCode = testExitCode.val
	} else if testCmd != "" {
		timeoutDur := time.Duration(testTimeout * float64(time.Second))
		exitCode, outputLog = RunTestCommand(ctx, testCmd, timeoutDur)
	} else {
		msg := "Nenhum comando de teste fornecido via --test-cmd e nenhum --test-exit-code fornecido. O fallback pesado silencioso foi eliminado por segurança."
		if jsonOutput {
			writeJSON(stdout, errorPayload{Status: "ERROR", Message: msg})
		} else {
			fmt.Fprintf(stderr, "❌ [JOIN_POINT: ERROR] %s\n", msg)
		}
		return 1
	}

	// 3. Evaluate Join Point
	var covPtr *float64
	if coverage.set {
		v := coverage.val
		covPtr = &v
	}

	result, err := EvaluateJoinPoint(EvaluationInput{
		TestExitCode:  exitCode,
		Iteration:     iteration,
		MaxIterations: maxIterations,
		Coverage:      covPtr,
		MinCoverage:   minCoverage,
	})
	if err != nil {
		fmt.Fprintf(stderr, "❌ [JOIN_POINT: ERROR] Parâmetro inválido: %v\n", err)
		return 1
	}

	// 4. Format output
	if jsonOutput {
		if outputLog != "" {
			result.Log = outputLog
		}
		writeJSON(stdout, result)
	} else {
		switch result.Status {
		case StatusApproved:
			fmt.Fprintf(stdout, "✅ [JOIN_POINT: APPROVED] %s\n", result.Message)
		case StatusReconcileRequired:
			fmt.Fprintf(stdout, "⚠️ [JOIN_POINT: RECONCILE_REQUIRED] %s\n", result.Message)
			if exitCode == 124 || strings.Contains(outputLog, "TIMEOUT:") {
				fmt.Fprintf(stderr, "🚨 [JOIN_POINT: TIMEOUT] %s\n", outputLog)
			}
		case StatusFailedContractIntegration:
			fmt.Fprintf(stdout, "🚨 [JOIN_POINT: FAILED_CONTRACT_INTEGRATION] %s\n", result.Message)
			if exitCode == 124 || strings.Contains(outputLog, "TIMEOUT:") {
				fmt.Fprintf(stderr, "🚨 [JOIN_POINT: TIMEOUT] %s\n", outputLog)
			}
		}
	}

	// 5. Deterministic exit code
	switch result.Status {
	case StatusApproved:
		return 0
	case StatusReconcileRequired:
		return 1
	case StatusFailedContractIntegration:
		return 2
	default:
		return 3
	}
}
