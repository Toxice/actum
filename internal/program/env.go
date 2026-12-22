package program

import (
	"maps"
	"slices"
)

// SecretEnv names the environment variables that hold this program's secrets or Actum's own. A child process
// gets none of them unless the program passes one with env(...).
func (p *Program) SecretEnv() []string {
	names := []string{"ACTUM_TOKEN", "ANTHROPIC_API_KEY"}
	for _, w := range p.Webhooks {
		if w.Token != "" {
			names = append(names, w.Token)
		}
	}
	return append(names, slices.Collect(maps.Keys(p.Secrets))...)
}
