package myagents

import "embed"

// EmbeddedAssets bundles canonical plugin and runtime configuration files
// directly into the aidd binary so `aidd install` works without cloning the repo.
//
//go:embed hooks.json plugin.json rules/AGENTS.md skills/*/SKILL.md agents/*/agent.md adapters/codex/hooks.json
var EmbeddedAssets embed.FS
