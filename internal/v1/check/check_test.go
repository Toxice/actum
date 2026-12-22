package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/program"
)

func checkFile(t *testing.T, path string) []*errs.Error {
	t.Helper()
	p, lerrs := program.Load(path)
	if len(lerrs) > 0 {
		t.Fatalf("load: %v", lerrs)
	}
	return Check(p)
}

func checkSrc(t *testing.T, src string) []*errs.Error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return checkFile(t, path)
}

// hard drops warnings.
func hard(es []*errs.Error) []*errs.Error {
	var out []*errs.Error
	for _, e := range es {
		if !e.Warning {
			out = append(out, e)
		}
	}
	return out
}

func find(es []*errs.Error, code string) *errs.Error {
	for _, e := range es {
		if e.Code == code {
			return e
		}
	}
	return nil
}

func TestCleanExample(t *testing.T) {
	t.Setenv("NOTION_KEY", "k")
	if es := checkFile(t, "testdata/clean.act"); len(es) != 0 {
		t.Fatalf("want no errors, got %v", es)
	}
}

func TestCodes(t *testing.T) {
	cases := []struct {
		file, code, where, fix string
		warning                bool
	}{
		{"unknown_name.act", "unknown_name", ":6:", "title", false},
		{"type_error.act", "type_error", ":6:", "interpolation", false},
		{"permission_denied.act", "permission_denied", ":6:", `allow net "x.com"`, false},
		{"missing_description.act", "missing_description", ":3:", "description", false},
		{"bad_name.act", "bad_name", ":3:", "snake_case", false},
		{"server_statements.act", "server_statements", ":3:", "action", false},
		{"webhook_token.act", "webhook_token", ":9:", "token", false},
		{"unsafe_retry_hint.act", "unsafe_retry_hint", ":3:", "safe", true},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			e := find(checkFile(t, filepath.Join("testdata", c.file)), c.code)
			if e == nil {
				t.Fatalf("no %s error", c.code)
			}
			if !strings.Contains(e.Where, c.where) || !strings.Contains(e.Fix, c.fix) || e.Warning != c.warning {
				t.Errorf("got where=%q fix=%q warning=%v", e.Where, e.Fix, e.Warning)
			}
		})
	}
}

const hdr = "server t \"t\"\nsecret KEY\n"

func actOnly(allow, body string) string {
	return "action a() -> any\n  \"d\"\n" + allow + "{\n" + body + "\n}\n"
}

func act(allow, body string) string { return hdr + actOnly(allow, body) }

func TestGradualAny(t *testing.T) {
	src := act(`  allow net "x.com"
`, `  let r = http.get("https://x.com")
  return r.whatever.deep + 1`)
	if es := hard(checkSrc(t, src)); len(es) != 0 {
		t.Fatalf("want none, got %v", es)
	}
}

func TestEveryErrorHasFixAndWhere(t *testing.T) {
	for _, f := range []string{"unknown_name", "type_error", "permission_denied", "missing_description", "bad_name", "server_statements", "webhook_token", "unsafe_retry_hint"} {
		for _, e := range checkFile(t, "testdata/"+f+".act") {
			if e.Fix == "" || e.Where == "" {
				t.Errorf("%s: empty fix or where in %+v", f, e)
			}
		}
	}
}

func TestSortedByPosition(t *testing.T) {
	src := hdr + "action a() -> int\n  \"d\"\n{\n  let x = 1 + \"a\"\n  return nope\n}\n"
	es := hard(checkSrc(t, src))
	if len(es) != 2 || es[0].Code != "type_error" || es[1].Code != "unknown_name" {
		t.Fatalf("got %v", es)
	}
}

func TestMore(t *testing.T) {
	cases := []struct {
		name, src, code, fix string
	}{
		{"unknown method lists methods", act("", `  return "a".lenn()`), "unknown_name", "starts_with"},
		{"unknown field on record", hdr + "type R = {name: str}\naction a(r: R) -> str\n  \"d\"\n{\n  return r.nmae\n}\n", "unknown_name", "name"},
		{"unknown module fn", act("", `  return json.parze("1")`), "unknown_name", "parse"},
		{"unknown named arg", act(`  allow net "x.com"
`, `  return http.get("https://x.com", hedaers: {})`), "unknown_name", "headers"},
		{"wrong arity", act("", `  return uuid(1)`), "type_error", "0"},
		{"run denied", act("", `  return run("git", ["status"])`), "permission_denied", `allow run "git"`},
		{"fs write denied", act(`  allow read "./data"
`, `  return fs.write("./data/a.txt", "x")`), "permission_denied", `allow write "./data"`},
		{"mcp denied", "server t \"t\"\nmcp gh = stdio \"x\"\naction a() -> any\n  \"d\"\n{\n  return gh.create_issue({})\n}\n", "permission_denied", `allow mcp "gh"`},
		{"llm denied", act("", `  return llm.ask("hi")`), "permission_denied", "allow llm"},
		{"store denied", act("", `  return store.get("k")`), "permission_denied", "allow store"},
		{"host in url prefix", act("", `  return http.get("https://y.com/{1}")`), "permission_denied", `allow net "y.com"`},
		{"arg type", hdr + "action b(n: int) -> int\n  \"d\"\n{\n  return n\n}\naction a() -> int\n  \"d\"\n{\n  return b(\"x\")\n}\n", "type_error", "int"},
		{"missing arg", hdr + "action b(n: int) -> int\n  \"d\"\n{\n  return n\n}\naction a() -> int\n  \"d\"\n{\n  return b()\n}\n", "type_error", "n"},
		{"return type", hdr + "action a() -> int\n  \"d\"\n{\n  return \"x\"\n}\n", "type_error", "int"},
		{"record missing field", hdr + "action a() -> {id: str}\n  \"d\"\n{\n  return {name: \"x\"}\n}\n", "type_error", "id"},
		{"unknown type", hdr + "action a(x: Nope) -> int\n  \"d\"\n{\n  return 1\n}\n", "unknown_name", "type"},
		{"bad type name", "server t \"t\"\ntype row = {a: int}\n", "bad_name", "PascalCase"},
		{"bad secret name", "server t \"t\"\nsecret notionKey\n", "bad_name", "UPPER_CASE"},
		{"bad param name", "server t \"t\"\naction a(myParam: int) -> int\n  \"d\"\n{\n  return 1\n}\n", "bad_name", "snake_case"},
		{"fail code literal", act("", `  fail(uuid(), "m")`), "bad_name", "snake_case"},
		{"fail code case", act("", `  fail("BadCode", "m")`), "bad_name", "snake_case"},
		{"fail code double underscore", act("", `  fail("a__b", "m")`), "bad_name", "snake_case"},
		{"fail code trailing underscore", act("", `  fail("a_", "m")`), "bad_name", "snake_case"},
		{"action name double underscore", "server t \"t\"\naction my__act() -> int\n  \"d\"\n{\n  return 1\n}\n", "bad_name", "snake_case"},
		{"webhook unknown action", "server t \"t\"\nsecret H\nwebhook \"/p\" do pong token H\n", "webhook_unknown_action", "action"},
		{"webhook unknown secret", "server t \"t\"\naction ping() -> int\n  \"d\"\n{\n  return 1\n}\nwebhook \"/p\" do ping token H\n", "unknown_secret", "secret"},
		{"mcp unknown secret", "server t \"t\"\nmcp s = http \"https://x.com/mcp\" auth NOPE\n", "unknown_secret", "secret"},
		{"field on int", act("", `  let n = 1
  return n.x`), "type_error", "int"},
		{"compare mismatch", act("", `  return 1 < "a"`), "type_error", "numbers"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := find(hard(checkSrc(t, c.src)), c.code)
			if e == nil {
				t.Fatalf("no %s in %v", c.code, checkSrc(t, c.src))
			}
			if !strings.Contains(e.Fix, c.fix) && !strings.Contains(e.Message, c.fix) {
				t.Errorf("want %q in fix or message: %+v", c.fix, e)
			}
		})
	}
}

func TestNoFalsePositives(t *testing.T) {
	ok := map[string]string{
		"null then reassign": act("", "  let best = null\n  best = 5\n  return best"),
		"int then float":     act("", "  let t = 0\n  t = t + 1.5\n  return t"),
		"lambda elem type":   act("", "  return [{n: 1}].map((x) => x.n)"),
		"fn skips perms":     "server t \"t\"\nfn get(u: str) -> any {\n  return http.get(u)\n}\naction a() -> any\n  \"d\"\n  allow net \"x.com\"\n{\n  return get(\"https://x.com\")\n}\n",
		"script allow":       "allow net \"x.com\"\nlet r = http.get(\"https://x.com\")\nreturn r\n",
		"optional as plain":  hdr + "action a(x: int?) -> int\n  \"d\"\n{\n  return x\n}\n",
		"run result":         act("  allow run \"python\"\n", `  return run("python", ["a"]).json()`),
		"fs in folder":       act("  allow read \"./data\"\n", `  return fs.read("./data/a.txt")`),
		"try catch":          act("", "  try {\n    return 1\n  } catch e {\n    return e.message\n  }"),
		"llm as":             act("  allow llm\n", `  return llm.ask("x", as: list<str>)`),
		"mcp allowed":        "server t \"t\"\nmcp gh = stdio \"x\"\naction a() -> any\n  \"d\"\n  allow mcp \"gh\"\n{\n  return gh.create_issue({})\n}\n",
		"pipe":               hdr + "fn dbl(x: int) -> int {\n  return x\n}\n" + actOnly("", "  return 1 |> dbl()"),
		"fail ok":            act("", `  fail("bad_input", "m", fix: "f")`),
	}
	for name, src := range ok {
		t.Run(name, func(t *testing.T) {
			if es := hard(checkSrc(t, src)); len(es) != 0 {
				t.Fatalf("want none, got %v", es)
			}
		})
	}
}

func TestMissingSecretWarning(t *testing.T) {
	t.Setenv("KEY", "")
	os.Unsetenv("KEY")
	e := find(checkSrc(t, hdr), "missing_secret")
	if e == nil || !e.Warning || !strings.Contains(e.Fix, "KEY") {
		t.Fatalf("got %+v", e)
	}
	t.Setenv("KEY", "v")
	if find(checkSrc(t, hdr), "missing_secret") != nil {
		t.Fatal("set in env: no warning expected")
	}
}

func TestClosest(t *testing.T) {
	if Closest("titel", []string{"body", "title"}) != "title" || Closest("zzzzz", []string{"title"}) != "" {
		t.Fatal("closest")
	}
}

func TestZeroArgCallsDoNotPanic(t *testing.T) {
	var calls []string
	for name := range globalFns {
		calls = append(calls, name+"()")
	}
	for mod, m := range mods {
		for fn := range m {
			calls = append(calls, mod+"."+fn+"()")
		}
	}
	for _, call := range calls {
		t.Run(call, func(t *testing.T) {
			es := checkSrc(t, act("  allow net \"x.com\"\n", "  let x = "+call+"\n  return x"))
			if e := find(es, "internal_error"); e != nil {
				t.Fatalf("checker panicked: %v", e)
			}
		})
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	e := panicError("boom")
	if e.Code != "internal_error" || e.Fix == "" || !strings.Contains(e.Message, "boom") {
		t.Fatalf("got %+v", e)
	}
}
