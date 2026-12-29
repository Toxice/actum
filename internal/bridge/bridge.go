// Package bridge is what runs inside an agent's session.
package bridge

import "github.com/toxice/ostio-cli/internal/errs"

// Me finds the active coding-agent session from registered harness adapters.
func Me(env func(string) string) (id, agent string, e *errs.Error) {
	a, id, e := Detect(env)
	if e != nil {
		return "", "", e
	}
	return id, a.DisplayName(), nil
}
