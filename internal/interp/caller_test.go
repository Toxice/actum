package interp

import (
	"context"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/parser"
)

func TestCaller(t *testing.T) {
	t.Parallel()
	rt := newRT(t, `action "who" { description = "d", output = str, do { caller } }
action "through" { description = "d", output = str, do { who() } }
action "each" { description = "d", output = any, do { range(2).map(then([caller, who()])) } }
action "own" { description = "d", input { caller: str "c" }, output = any, do { [input.caller, _.caller, caller, {caller: 1}.get("caller")] } }
`, fakeHost{})
	for _, tc := range []struct{ name, from, args, want string }{
		{"who", "", "", `"local"`},
		{"who", "dana", "", `"dana"`},
		{"through", "dana", "", `"dana"`},
		{"each", "dana", "", `[["dana","dana"],["dana","dana"]]`},
		{"own", "dana", `{"caller":"x"}`, `["x","x","dana",1]`},
	} {
		ctx := context.Background()
		if tc.from != "" {
			ctx = WithCaller(ctx, tc.from)
		}
		v, err := rt.Call(ctx, tc.name, obj(t, tc.args))
		if got := result(t, v, err); got != tc.want {
			t.Errorf("%s from %q = %s, want %s", tc.name, tc.from, got, tc.want)
		}
	}
}

// Code Mode and hooks have no caller, but an action a script calls does, and an unchecked .as(caller) still reads back.
func TestCallerOutsideActions(t *testing.T) {
	t.Parallel()
	rt := newRT(t, `action "who" { description = "d", output = str, do { caller } }
hook "h" { on = before_tool, match = "x", do { DENY(caller) } }
`, fakeHost{})
	ctx := WithCaller(context.Background(), "dana")
	for src, want := range map[string]string{`caller`: "!unknown_name", `who()`: `"dana"`, `then("a").as(caller).then(caller)`: `"a"`} {
		v, err := rt.RunCodeMode(ctx, chain(t, src))
		if got := result(t, v, err); got != want {
			t.Errorf("code mode %s = %s, want %s", src, got, want)
		}
	}
	_, err := rt.Call(ctx, "h", nil)
	if err == nil || err.Code != "unknown_name" {
		t.Errorf("hook: got %v, want unknown_name", err)
	}
}

func chain(t *testing.T, src string) *ast.Chain {
	t.Helper()
	c, err := parser.ParseChain("script", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return c
}
