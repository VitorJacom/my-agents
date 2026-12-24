package doctor

import "github.com/VitorJacom/my-agents/internal/installer"

func checkRuntimeHooks(home, repo string) []CheckResult {
	summary := CheckResult{Name: "runtime-hooks", Status: StatusWarn, Message: "no AGY or Codex installation found", FixCmd: "mya install"}
	if home == "" {
		summary.Message = "unable to determine home directory to inspect runtime hooks"
		return []CheckResult{summary}
	}
	checks := []CheckResult{summary}
	for _, runtime := range []string{"agy", "codex"} {
		check := CheckResult{Name: "runtime-hooks/" + runtime, Status: StatusPass, Message: "absent (optional)"}
		present, err := installer.InspectRuntime(home, repo, runtime)
		switch {
		case err != nil:
			check.Status = StatusFail
			check.Message = err.Error()
			check.FixCmd = "mya install --runtime " + runtime
			checks[0].Status = StatusFail
			checks[0].Message = "invalid runtime configuration"
			checks[0].FixCmd = ""
		case present:
			check.Message = "hooks, executable and rules verified on disk"
			if checks[0].Status == StatusWarn {
				checks[0].Status = StatusPass
				checks[0].Message = "installed runtime configurations verified on disk"
				checks[0].FixCmd = ""
			}
		}
		checks = append(checks, check)
	}
	return checks
}
