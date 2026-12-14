package antigravity

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.Integrator = (*Module)(nil)

// Integration says Antigravity reads skills from ~/.agents/skills (agy and the desktop app
// both do; OpenCode reads the same copy). Its approval rules for hopsesh's commands are a
// file hopsesh owns, {gemini}/hopsesh/antigravity/rules.json, which hopsesh's hook applies
// to run_command calls (it answers "allow" or "ask"); Antigravity's own settings are never
// edited. Without the hook (hopsesh notices install) the rules do nothing.
func (m *Module) Integration(h agent.Host, in agent.Install) agent.Integration {
	ig := agent.Integration{SkillDir: h.Path().Join(h.Facts().Home, ".agents", "skills")}
	if f := rulesFile(h, in); f != "" {
		ig.Rules = &agent.RuleFile{Path: f, Owned: true, Render: agent.RulesFile}
	}
	return ig
}
