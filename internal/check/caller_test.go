package check

import (
	"strings"
	"testing"
)

func TestCaller(t *testing.T) {
	const who = `action "who" { description = "d", output = str, do { caller } }` + "\n"
	for _, src := range []string{
		who,
		who + `action "a" { description = "d", input { caller: str "c" }, output = str, do { ["{input.caller}{_.caller}{caller}", {caller: "r"}.get("caller")].join("") } }`,
		who + `action "caller" { description = "d", output = str, do { caller() } }`,
		who + `test "t" { mock caller = "dana", expect who() == caller }`,
		`api "caller" { base = "https://example.com" }` + "\n" + `action "a" { description = "d", output = any, do { GET(caller, "/x") } }`,
	} {
		if es := hard(checkSrc(t, block(src))); len(es) > 0 {
			t.Errorf("%s: %v (fix: %s)", src, es[0], es[0].Fix)
		}
	}
	for _, tc := range []struct{ src, code, text string }{
		{`action "a" { description = "d", output = int, do { then(caller + 1) } }`, "type_error", "str"},
		{`action "a" { description = "d", output = str, do { then("x").as(caller) } }`, "bad_name", "caller already means"},
		{`hook "h" { on = before_tool, match = "x", do { DENY(caller) } }`, "unknown_name", "hook"},
		{`api "x" { base = "https://example.com", headers = {a: caller} }`, "unknown_name", "actions, scripts and tests"},
		{who + `schedule "s" { every = 1h, action = a, with = {by: caller} }` + "\n" + `action "a" { description = "d", input { by: str "b" }, output = str, do { input.by } }`, "validation_error", "cannot be computed"},
	} {
		e := find(checkSrc(t, block(tc.src)), tc.code)
		if e == nil || !strings.Contains(e.Message+" "+e.Fix, tc.text) {
			t.Errorf("%s: got %v, want %s with %q in %v", tc.src, e, tc.code, tc.text, checkSrc(t, block(tc.src)))
		}
	}
}
