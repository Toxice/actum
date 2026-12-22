package check

import "testing"

// header(name, v) and catch("code", X) may repeat on one step; every other option stands once (design 5.2a).
func TestRepeatedOptions(t *testing.T) {
	get := `GET("https://x/")`
	runRules(t, []rule{
		{"same header", act(get + `.header("X-A", "1").header("X-A", "2")`), "bad_option", "once"},
		{"same header, other case", act(get + `.header("X-A", "1").header("x-a", "2")`), "bad_option", "once"},
		{"same code", act(get + `.catch("a", 1).catch("a", 2)`), "bad_option", "once"},
		{"two general catches", act(get + `.catch(1).catch(2)`), "bad_option", "once"},
		{"catch types join", typed("int", `LOG("x").then(1).catch("a_b", 2).catch("s")`), "type_error", "int"},
		{"coded catch types join", typed("int", `LOG("x").then(1).catch("a_b", "s").catch(2)`), "type_error", "int"},
	})
	for name, chain := range map[string]string{
		"headers":       get + `.header("a", "1").header("b", "2")`,
		"catches":       get + `.catch("a", 1).catch("b", 2).catch(3)`,
		"general first": `input.xs.map(_).catch(3).catch("a", 1)`,
		"on a call":     `one(path: "a").catch("a", "x").catch("b", "y")`,
		"built at run":  get + `.header("x-{input.n}", "1").header("x-{input.n}", "2")`,
		"one step each": get + `.header("a", "1").then(` + get + `.header("a", "2")).catch(1).then(_).catch(2)`,
	} {
		if es := hard(checkSrc(t, act(chain))); len(es) != 0 {
			t.Errorf("%s: %v", name, es)
		}
	}
}
