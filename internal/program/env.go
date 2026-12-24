package program

import (
	"maps"
	"slices"
)

// SecretEnv names the environment variables that hold this program's secrets or Actum's own. A RUN program
// gets none of them unless the program passes one with env(...).
func (p *Program) SecretEnv() []string {
	// MCPEnv has ANTHROPIC_API_KEY already; the other LLM keys are hidden from RUN programs only
	return append(p.MCPEnv(), "OPENAI_API_KEY", "GEMINI_API_KEY")
}

// MCPEnv is what a stdio MCP server does not inherit. It keeps the OpenAI and Gemini keys, which a server may
// need as its own, unless the program declares one as a secret or a webhook token.
func (p *Program) MCPEnv() []string {
	names := []string{"ACTUM_TOKEN", "ACTUM_A2A_TOKEN", "ANTHROPIC_API_KEY"}
	for _, w := range p.Webhooks {
		if w.Token != "" {
			names = append(names, w.Token)
		}
	}
	return append(names, slices.Collect(maps.Keys(p.Secrets))...)
}
