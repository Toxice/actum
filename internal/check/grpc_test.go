package check

import "testing"

func TestGRPCTargetRule(t *testing.T) {
	act := func(target string) string {
		return `action "a" { description = "d", output = any, do { GRPC("` + target + `", {}) } }`
	}
	runRules(t, []rule{
		{"no port", act("grpcs://h/p.S/M"), "validation_error", "host:port"},
		{"not grpc", act("https://h:1/p.S/M"), "validation_error", "host:port"},
		{"no method", act("grpcs://h:1/p.S"), "validation_error", "Method"},
	})
}
