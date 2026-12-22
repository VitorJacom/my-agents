package guard

import (
	"testing"
)

func TestCodexReadOnlyTelemetryCommandsAllowed(t *testing.T) {
	allowed := []string{
		`nl -ba src/game/systems/BiomeRenderer.ts | sed -n '350,920p'`,
		`sed -n '350,560p' src/game/systems/BiomeRenderer.ts`,
		`sed -n '400,610p' src/game/systems/BiomeRenderer.ts && sed -n '610,910p' src/game/systems/BiomeRenderer.ts`,
		`git diff --unified=20 -- src/game/systems/BiomeRenderer.ts | sed -n '250,620p'`,
		`rg -n "foo|bar" src 2>/dev/null | head -80`,
		`rg -n "foo" src 2>/dev/null`,
		`rg -n "foo" src 2>/dev/null && cat README.md`,
		`sed -n '1,50p;51q' file.ts`,
		`sed -n '/a;b/p' file.ts`,
		`sed -n '1,20!p' file.ts`,
		`sed -n '$p' file.ts`,
		`sed -n -e '1,10p' -e '20,30p' file.ts`,
		`sed --expression='1,10p' file.ts`,
		`sed --quiet '1,+5p' file.ts`,
	}

	for _, cmd := range allowed {
		t.Run(cmd, func(t *testing.T) {
			chain, err := tokenizeWorkflowChain(cmd)
			if err != nil {
				t.Fatalf("tokenizeWorkflowChain(%q) unexpected error: %v", cmd, err)
			}
			for _, segments := range chain {
				for _, seg := range segments {
					if !isReadOnlyWorkflowCommand(seg) {
						t.Errorf("command %q segment %v was NOT classified as read-only", cmd, seg)
					}
				}
			}
		})
	}
}

func TestCodexReadOnlyTelemetryUnsafeVariantsBlocked(t *testing.T) {
	blockedSed := []string{
		`sed -i 's/a/b/' file.ts`,
		`sed --in-place 's/a/b/' file.ts`,
		`sed --in-place=.bak '1,5p' file.ts`,
		`sed -ni '1,5p' file.ts`,
		`sed -in '1,5p' file.ts`,
		`sed -f script.sed file.ts`,
		`sed -nf script.sed file.ts`,
		`sed --file script.sed file.ts`,
		`sed --file=script.sed file.ts`,
		`sed --follow-symlinks -n '1,5p' file.ts`,
		`sed -n '1w /tmp/leak.txt' file.ts`,
		`sed -e '1e id' file.ts`,
		`sed 's/a/b/e' file.ts`,
		`sed 's/a/b/w out.txt' file.ts`,
		`sed '1r /etc/passwd' file.ts`,
		`sed -n '1,5p;1w /tmp/x' file.ts`,
		`sed -n '' file.ts`,
		`sed -n`,
		`sed -n '1,5' file.ts`,
	}

	for _, cmd := range blockedSed {
		t.Run("sed/"+cmd, func(t *testing.T) {
			chain, err := tokenizeWorkflowChain(cmd)
			if err != nil {
				return
			}
			if len(chain) == 1 && len(chain[0]) == 1 && isReadOnlyWorkflowCommand(chain[0][0]) {
				t.Errorf("unsafe sed command %q was erroneously allowed as read-only", cmd)
			}
		})
	}

	blockedRedirects := []string{
		`rg -n foo src 2>/tmp/out.txt`,
		`cat a >/dev/null`,
		`rg foo 2>/dev/null2`,
		`rg foo 1>/dev/null`,
		`cat a >>out.txt`,
		`cat <in.txt`,
	}

	for _, cmd := range blockedRedirects {
		t.Run("redirect/"+cmd, func(t *testing.T) {
			if _, err := tokenizeWorkflowChain(cmd); err == nil {
				t.Errorf("unsafe redirect command %q was erroneously tokenized", cmd)
			}
		})
	}
}
