package check

import "testing"

func TestHookBlocks(t *testing.T) {
	hook := func(attrs, body string) string {
		return "hook \"h\" {\n  description = \"d\"\n  " + attrs + "\n  do { " + body + " }\n}\n"
	}
	const before, after, stop = "on = before_tool\n  match = \"Bash\"", "on = after_tool\n  match = \"Bash\"", "on = stop"
	for _, c := range []struct{ name, src, want string }{
		{"all before", hook(before, `DENY("x").tap(CONFIRM("y")).tap(REWRITE({a: 1})).tap(NOTE("z"))`), ""},
		{"deny after", hook(after, `DENY("x").tap(NOTE("z"))`), ""},
		{"deny stop", hook(stop, `DENY("x")`), ""},
		{"confirm after", hook(after, `CONFIRM("x")`), "bad_hook"},
		{"rewrite after", hook(after, `REWRITE({a: 1})`), "bad_hook"},
		{"note stop", hook(stop, `NOTE("x")`), "bad_hook"},
		{"confirm stop", hook(stop, `CONFIRM("x")`), "bad_hook"},
		{"bad on", hook("on = prompt\n  match = \"x\"", `LOG("x")`), "bad_hook"},
		{"no on", hook("match = \"x\"", `LOG("x")`), "bad_hook"},
		{"no match", hook("on = before_tool", `LOG("x")`), "bad_hook"},
		{"match on stop", hook("on = stop\n  match = \"x\"", `LOG("x")`), "bad_hook"},
		{"bad regex", hook("on = before_tool\n  match = \"(\"", `LOG("x")`), "bad_hook"},
		{"go-only regex", hook("on = before_tool\n  match = \"(?i)bash\"", `LOG("x")`), "bad_hook"},
		{"group", hook("on = before_tool\n  match = \"(?:a|b).*\"", `LOG("x")`), ""},
	} {
		list := hard(checkSrc(t, c.src))
		got := ""
		if len(list) > 0 {
			got = list[0].Code
		}
		if got != c.want {
			t.Errorf("%s: got %q %v, want %q", c.name, got, list, c.want)
		}
	}
}
