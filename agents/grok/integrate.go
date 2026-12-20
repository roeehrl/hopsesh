package grok

import "github.com/roeehrl/hopsesh/sdk/agent"

// Integration places hopsesh's skill in the shared ~/.agents/skills folder
// (discovered with thirdParty: false in Grok Build's agent-host-daemon) and
// approval rules in {grok}/hopsesh/grok/rules.json.
func (*Module) Integration(h agent.Host, in agent.Install) agent.Integration {
	ig := agent.Integration{
		SkillDir: h.Path().Join(h.Facts().Home, ".agents", "skills"),
	}
	if f := rulesFile(h, in); f != "" {
		ig.Rules = &agent.RuleFile{Path: f, Owned: true, Render: agent.RulesFile}
	}
	return ig
}
