package interp

import (
	"context"
	"testing"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/parser"
	"github.com/toxice/actum/internal/program"
	"github.com/toxice/actum/internal/steps"
)

// pending are the steps of design 5.4 with no evaluator yet: GRPC waits for Tasks 17-18.
var pending = map[string]bool{"GRPC": true}

// TestEveryStepImplemented: a step the parser and checker accept must not fail as "not built" when it runs.
func TestEveryStepImplemented(t *testing.T) {
	for _, name := range steps.Names(steps.Effect, steps.Decision) {
		if built := effects[name] != nil; built == pending[name] {
			t.Errorf("%s: built = %v, listed as pending = %v", name, built, pending[name])
		}
	}
	// one working chain per pure step
	chains := map[string]string{
		"then": `1.then(2)`, "map": `[1].map(_)`, "tap": `1.tap(2)`, "as": `1.as(x)`, "check": `1.check(int)`,
		"filter": `[1].filter(true)`, "find": `[1].find(true)`, "any": `[1].any(true)`, "all": `[1].all(true)`,
		"sort_by": `[1].sort_by(_)`, "take": `[1].take(1)`, "append": `[1].append(2)`, "join": `["a"].join(",")`,
		"range": `range(2)`, "get": `{a: 1}.get("a")`, "or": `null.or(1)`, "contains": `"a".contains("a")`,
		"starts_with": `"a".starts_with("a")`, "ends_with": `"a".ends_with("a")`, "matches": `"a".matches("a")`,
		"merge": `{a: 1}.merge({b: 2})`, "when": `1.when(true, 2)`, "reverse": `[1].reverse()`, "first": `[1].first()`,
		"len": `[1].len()`, "sum": `[1].sum()`, "min": `[1].min()`, "max": `[1].max()`, "unique": `[1].unique()`,
		"keys": `{a: 1}.keys()`, "values": `{a: 1}.values()`, "json": `"1".json()`, "text": `1.text()`,
		"trim": `"a".trim()`, "lower": `"a".lower()`, "upper": `"a".upper()`, "last": `[1].last()`,
		"split": `"a".split()`, "pick": `{a: 1}.pick("a")`, "omit": `{a: 1}.omit("a")`, "replace": `"a".replace("a", "b")`,
	}
	rt := New(&program.Program{Actions: nil}, nil)
	for _, name := range steps.Names(steps.Pure) {
		src, ok := chains[name]
		if !ok {
			t.Errorf("no chain here runs the step %s", name)
			continue
		}
		c, perr := parser.ParseChain("steps", []byte(src))
		if perr != nil {
			t.Errorf("%s: %v", name, perr)
			continue
		}
		var err *errs.Error
		if _, err = rt.RunCodeMode(context.Background(), c); err != nil {
			t.Errorf("%s: %s failed: %v", name, src, err)
		}
	}
}
