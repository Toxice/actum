package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/steps"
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

const hdr = `secret KEY
setting SKU = "s"
api "gh" { base = "https://api.github.com" }
script "helper" { input { n: int, m: int = 1 }, do { input.n } }
hook "guard" { on = before_tool, match = "Bash", do { input.tool } }
action "one" {
  description = "d"
  input { path: str "p" }
  output = any
  do { input.path }
}
`

// act wraps a chain in an action after the shared header.
func act(chain string) string {
	return hdr + "action \"a\" {\n  description = \"d\"\n  input { n: int \"n\", xs: list<any> \"xs\" }\n  output = any\n  do {\n    " + chain + "\n  }\n}\n"
}

func block(src string) string { return hdr + src + "\n" }

type rule struct{ name, src, code, fix string }

func runRules(t *testing.T, rules []rule) {
	for _, c := range rules {
		t.Run(c.name, func(t *testing.T) {
			es := hard(checkSrc(t, c.src))
			if len(es) != 1 || es[0].Code != c.code {
				t.Fatalf("want one %s, got %v", c.code, es)
			}
			if !strings.Contains(es[0].Fix, c.fix) || es[0].Where == "" || es[0].Fix == "" {
				t.Errorf("want %q in the fix: %+v", c.fix, es[0])
			}
		})
	}
}

func TestBlockRules(t *testing.T) {
	action := func(attrs string) string { return block(`action "b" { ` + attrs + ` }`) }
	const ok = `description = "d", output = int, do { 1 }`
	runRules(t, []rule{
		{"no description", action(`output = int, do { 1 }`), "missing_description", "description"},
		{"input without description", action(`input { n: int }, ` + ok), "missing_description", "n: int"},
		{"no output", action(`description = "d", do { 1 }`), "bad_block", "output"},
		{"no do", action(`description = "d", output = int`), "bad_block", "do {"},
		{"script without do", block(`script "s" { }`), "bad_block", "do {"},
		{"empty input", action(`input { }, ` + ok), "bad_block", "input"},
		{"action name", block(`action "doIt" { ` + ok + ` }`), "bad_name", "do_it"},
		{"script name", block(`script "a__b" { do { 1 } }`), "bad_name", "snake_case"},
		{"type name", block(`type row = {a: int}`), "bad_name", "Row"},
		{"secret name", block(`secret notionKey`), "bad_name", "NOTION_KEY"},
		{"setting name", block(`setting sku`), "bad_name", "SKU"},
		{"named after a step", block(`action "filter" { ` + ok + ` }`), "bad_name", "another name"},
		{"named run_script in Code Mode", block(`server "s" { codemode = true }` + "\n" + `action "run_script" { ` + ok + ` }`), "duplicate_name", "another name"},
		{"named after an option", block(`script "retry" { do { 1 } }`), "bad_name", "another name"},
		{"duplicate input", action(`input { n: int "n", n: str "n" }, ` + ok), "duplicate_name", "one n"},
		{"duplicate output", action(`description = "d", output { a: int, a: int }, do { {a: 1} }`), "duplicate_name", "one a"},
		{"duplicate type field", block(`type R = {a: int, b: list<{c: int, c: str}>}`), "duplicate_name", "one c"},
		{"duplicate check field", act(`input.xs.check({k: int, k: int})`), "duplicate_name", "one k"},
		{"unknown type", action(`input { n: Nope "n" }, ` + ok), "unknown_name", "type"},
		{"unknown check type", act(`input.xs.check(Nope)`), "unknown_name", "type"},
		{"webhook no token", block(`webhook "/p" { action = one }`), "webhook_token", "token ="},
		{"webhook unknown secret", block(`webhook "/p" { token = H, action = one }`), "unknown_secret", "secret H"},
		{"webhook unknown action", block(`webhook "/p" { token = KEY, action = pong }`), "unknown_name", "action"},
		{"webhook to a script", block(`webhook "/p" { token = KEY, action = helper }`), "unknown_name", "action"},
		{"schedule to a hook", block(`schedule "s" { every = 1m, action = guard }`), "unknown_name", "action"},
		{"schedule unknown action", block(`schedule "s" { every = 1m, action = oen }`), "unknown_name", "one"},
		{"a2a unknown action", block(`server "s" { a2a { action = nope, version = "1" } }`), "unknown_name", "action"},
		{"a2a to a script", block(`server "s" { a2a { action = helper, version = "1" } }`), "unknown_name", "action"},
		{"a2a no action", block(`server "s" { a2a { version = "1" } }`), "bad_block", "action ="},
		{"a2a unknown in list", block(`server "s" { a2a { actions = [one, nope], version = "1" } }`), "unknown_name", "action"},
		{"a2a twice", block(`server "s" { a2a { actions = [one, one], version = "1" } }`), "bad_block", "once"},
		{"a2a empty list", block(`server "s" { a2a { actions = [], version = "1" } }`), "bad_block", "actions ="},
		{"a2a turns low", block(`server "s" { a2a { action = one, version = "1", turns = 0 } }`), "bad_block", "1 to 200"},
		{"a2a turns high", block(`server "s" { a2a { action = one, version = "1", turns = 201 } }`), "bad_block", "1 to 200"},
		{"a2a no version", block(`server "s" { a2a { action = one } }`), "bad_block", "version ="},
		{"schedule missing input", block(`schedule "s" { every = 1m, action = one }`), "validation_error", "path"},
		{"schedule unknown input", block(`schedule "s" { every = 1m, action = one, with = {path: "p", x: 1} }`), "validation_error", "path"},
		{"schedule computed input", block(`schedule "s" { every = 1m, action = one, with = {path: KEY} }`), "validation_error", "literal"},
		{"at time", block(`schedule "s" { at = "25:00 UTC", action = one, with = {path: "p"} }`), "bad_schedule", "09:00"},
		{"at zone", block(`schedule "s" { at = "09:00 Moon/Base", action = one, with = {path: "p"} }`), "bad_schedule", "09:00"},
		{"at text", block(`schedule "s" { at = "noon", action = one, with = {path: "p"} }`), "bad_schedule", "09:00"},
		{"cron text", block(`schedule "s" { cron = "often", action = one, with = {path: "p"} }`), "bad_schedule", "cron"},
		{"every zero", block(`schedule "s" { every = 0s, action = one, with = {path: "p"} }`), "bad_schedule", "every"},
		{"mcp unknown secret", block(`mcp "m" { http = "https://x.com/mcp", auth = NOPE }`), "unknown_secret", "secret NOPE"},
		{"api unknown secret", block(`api "x" { base = "https://x.com", auth = NOPE }`), "unknown_secret", "secret NOPE"},
		{"api unknown basic secret", block(`api "x" { base = "https://x.com", auth = basic(KEY, NOPE) }`), "unknown_name", "NOPE"},
		{"api auth literal", block(`api "x" { base = "https://x.com", auth = "t" }`), "type_error", "secret"},
		{"api auth basic arity", block(`api "x" { base = "https://x.com", auth = basic(KEY) }`), "type_error", "basic("},
		{"api header step", block(`api "x" { base = "https://x.com", headers = {a: UUID()} }`), "type_error", "literal"},
	})
}

func TestChainRules(t *testing.T) {
	runRules(t, []rule{
		{"when twice", act(`input.n.when(_ == 1, 1).when(_ == 2, 2)`), "parse_error", "merge"},
		{"when block twice", act(`input.n.when { _ == 1 => 1 }.when { _ == 2 => 2 }`), "parse_error", "merge"},
		{"when call then block", act(`input.n.when(_ == 1, 1).when { _ == 2 => 2 }`), "parse_error", "merge"},
		{"when block not bool", act(`input.n.when { _ => 1 }`), "type_error", "!= null"},
		{"when odd", act(`input.n.when(_ == 1, 1, _ == 2)`), "type_error", "condition"},
		{"when one arg", act(`input.n.when(_ == 1)`), "type_error", "when("},
		{"when not bool", act(`input.n.when(_, 1)`), "type_error", "!= null"},
		{"second when condition not bool", act(`input.n.when(_ == 1, 1, "x", 2)`), "type_error", "!= null"},
		{"filter not bool", act(`range(3).filter(_ + 1)`), "type_error", "!= null"},
		{"find not bool", act(`range(3).find(1)`), "type_error", "!= null"},
		{"any not bool", act(`range(3).any("yes")`), "type_error", "!= null"},
		{"all not bool", act(`range(3).all(_)`), "type_error", "!= null"},
		{"when named", act(`input.n.when(_ == 1, 1, otherwise: 2)`), "type_error", "else"},
		{"retry after map", act(`input.xs.map(_).retry(2)`), "bad_option", "effect"},
		{"timeout after pure", act(`input.xs.len().timeout(1s)`), "bad_option", "timeout"},
		{"option twice", act(`GET("https://x/").timeout(1s).timeout(2s)`), "bad_option", "once"},
		{"option with no step", act(`input.xs.retry(2)`), "bad_option", "after"},
		{"option after field", act(`GET("https://x/").items.retry(2)`), "bad_option", "after"},
		{"option as head", act(`timeout(2s)`), "bad_option", "after"},
		{"option in arguments", act(`then(limit(2))`), "bad_option", "after"},
		{"limit after effect", act(`GET("https://x/").limit(2)`), "bad_option", "map"},
		{"plain retry POST", act(`POST("https://x/", {}).retry(2)`), "bad_option", "retry(2, safe)"},
		{"plain retry RUN", act(`RUN("git").retry(2)`), "bad_option", "retry(2, safe)"},
		{"plain retry call", act(`one(path: "a").retry(2)`), "bad_option", "retry(2, safe)"},
		{"retry ASK", act(`ASK("https://x", "m").retry(2, safe)`), "bad_option", "ASK"},
		{"retry KV", act(`KV("a").retry(2)`), "bad_option", "KV"},
		{"retry second arg", act(`GET("https://x/").retry(2, often)`), "type_error", "safe"},
		{"raw on a call", act(`one(path: "a").raw()`), "bad_option", "raw"},
		{"header arity", act(`GET("https://x/").header("a")`), "type_error", "header("},
		{"catch code not literal", act(`GET("https://x/").catch(input.n, 1)`), "type_error", "code"},
		{"unknown step", act(`input.xs.fliter(_)`), "unknown_name", "filter"},
		{"unknown head step", act(`GTE("https://x/")`), "unknown_name", "GET"},
		{"unknown action call", act(`onee(path: "a")`), "unknown_name", "one"},
		{"basic outside auth", act(`basic("a", "b")`), "unknown_name", "auth("},
		{"hook call", act(`guard(tool: "x")`), "unknown_name", "hook"},
		{"call without argument", act(`input.xs.one()`), "type_error", "path: value"},
		{"call positional", act(`one("x")`), "type_error", "path: value"},
		{"call unknown argument", act(`one(path: "a", q: 1)`), "type_error", "path: value"},
		{"call argument twice", act(`one(path: "a", path: "b")`), "type_error", "once"},
		{"step arity", act(`input.xs.first(1)`), "type_error", "first()"},
		{"step named arg", act(`input.xs.join(sep: ",")`), "type_error", "join("},
		{"GET two urls", act(`GET("https://x/", "y")`), "type_error", "GET(url)"},
		{"GET api without path", act(`GET(gh)`), "type_error", "path"},
		{"api as a value", act(`gh`), "unknown_name", "GET"},
		{"action as a value", act(`input.xs.map(one)`), "unknown_name", "one("},
		{"as an effect step name", act(`input.n.as(GET)`), "bad_name", "another name"},
		{"as LLM", act(`input.n.as(LLM)`), "bad_name", "another name"},
		{"as DENY", act(`input.n.as(DENY)`), "bad_name", "another name"},
		{"as _", act(`input.n.as(_)`), "bad_name", "another name"},
		{"as caller", act(`input.n.as(caller)`), "bad_name", "another name"},
		{"as a setting name", act(`input.n.as(SKU)`), "bad_name", "another name"},
		{"as an api name", act(`input.n.as(gh)`), "bad_name", "another name"},
		{"as a secret name", act(`input.n.as(KEY)`), "bad_name", "another name"},
		{"as input", act(`input.n.as(input)`), "bad_name", "another name"},
		{"as an action name", act(`input.n.as(one)`), "bad_name", "another name"},
		{"as duplicate lowercase step name", act(`input.n.as(text).as(text)`), "duplicate_name", "text"},
		{"let bad name GET", act("let GET = 1\n1"), "bad_name", "another name"},
		{"let bad name input", act("let input = 1\n1"), "bad_name", "another name"},
		{"let bad name _", act("let _ = 1\n1"), "bad_name", "another name"},
		{"let bad name secret", act("let KEY = 1\n1"), "bad_name", "another name"},
		{"let bad name action", act("let one = 1\n1"), "bad_name", "another name"},
		{"let duplicate", act("let x = 1\nlet x = 2\nx"), "duplicate_name", "x"},
		{"let then as duplicate", act("let x = 1\nx.as(x)"), "duplicate_name", "x"},
		{"secret leak before as", act(`KEY.as(text)`), "secret_leak", "auth(KEY)"},
		{"as a string", act(`input.n.as("x")`), "type_error", ".as("},
		{"as twice", act(`input.n.as(x).as(x)`), "duplicate_name", "x"},
		{"used before", act(`then(x).then(input.n.as(x))`), "unknown_name", ".as("},
		{"after the map", act(`input.xs.map(_.as(x)).then(x)`), "unknown_name", ".as("},
		{"after an argument", act(`{p: input.n.as(x), q: x}`), "unknown_name", ".as("},
		{"unknown name in interpolation", act(`"{nope}"`), "unknown_name", ".as("},
		{"range after a dot", act(`input.n.range(3)`), "parse_error", "start"},
		{"decision outside a hook", act(`DENY("no")`), "bad_hook", "hook"},
		{"bad regex", act(`"x".matches("(")`), "validation_error", "regular expression"},
		{"bad raw regex", act(`"x".matches(r"[unclosed")`), "validation_error", "regular expression"},
		{"input in a test", block(`test "t" { expect input.n == 1 }`), "unknown_name", ".as("},
		{"test call without argument", block(`test "t" { expect one() == 1 }`), "type_error", "path: value"},
		{"test call fails otherwise", block(`test "t" { expect one() fails "http_error" }`), "type_error", "path: value"},
		{"test hook argument", block(`test "t" { expect guard(tol: "x") == null }`), "type_error", "tool: value"},
		{"mock value", block(`test "t" { mock UUID = [nope] }`), "unknown_name", ".as("},
	})
}

// Forms the design allows that must stay quiet.
func TestNoFalsePositiveRules(t *testing.T) {
	ok := map[string]string{
		"names":                              act(`input.n.as(x).then(x).then(input.n.as(y).then(y)).then(x)`),
		"api step":                           act(`GET(gh, "/x").then(POST(gh, "/y", {}))`),
		"options":                            act(`POST("https://x/", {}).retry(2, safe).timeout(1s).auth(basic(KEY, SKU)).header("a", "b").query({q: 1}).raw().catch("http_error", _.message)`),
		"plain retry":                        act(`LLM("x").system("s").retry(2).model("m").max_tokens(5).catch(null)`),
		"map options":                        act(`input.xs.map(one(path: _).timeout(1s).retry(1, safe)).limit(2).catch([])`),
		"map names":                          act(`input.xs.map(_.as(x).then(x)).map(_.as(x)).then(1.as(x))`),
		"other steps":                        act(`range(3).map(when(_ == 1, "a", _ == 2, "b", else: "c")).last().split().map({a: _, b: 1}.pick("a", "b"))`),
		"run":                                act(`RUN("git", []).cwd("./x").stdin("s").env({K: KEY})`),
		"script default":                     act(`helper(n: 1)`),
		"unknown conditions":                 act(`input.xs.filter(_).find(_.ok).then([_]).any(_).when(_, 1)`),
		"expect fails":                       block(`test "t" { expect one() fails "validation_error" }`),
		"hook test":                          block(`test "t" { expect guard(tool: "Bash", args: {}, result: 1, session: "s", cwd: "/") == null }`),
		"schedules":                          block(`schedule "a" { cron = "TZ=Asia/Jerusalem 0 9 * * 1", action = one, with = {path: "p"} }` + "\n" + `schedule "b" { at = "09:00 UTC", action = one, with = {path: "p"} }` + "\n" + `schedule "c" { every = 1ms, action = one, with = {path: "p"} }`),
		"as lowercase step and option names": act(`" hi ".as(text).then(text.trim()).as(query).then({body: text, q: query, s: "{text}", n: "{text.len()}"}).then(1).as(model).then(2).as(limit).then(3).as(first).then(model + limit + first).then(1.as(text).then(text.text()))`),
		"as shadow lowercase in map":         act(`"outer".as(text).then(["a", "b"].map(_.as(text).then("{text}!"))).then("{text}")`),
		"let bindings":                       act("let text = \" hi \"\nlet n = text.trim().len()\nlet doubled = n * 2\n{text: text.trim(), doubled: doubled}"),
		"let with when block":                act("let n = input.n\nwhen {\n  n == 0 => \"zero\"\n  else => \"nonzero\"\n}"),
		"raw strings":                        act(`"2026-12-27".matches(r"^\d{4}-\d{2}-\d{2}$").then(r"{KEY}").then(r"C:\Users\docs\").then(r"""{"ok": true}""").then(1.as(r).then(r == 1))`),
		"raw hook match":                     block(`hook "h" { on = before_tool, match = r"Bash|Edit", do { input.args.command.or("").when(_.matches(r"\.\."), DENY("no")) } }`),
		"when block":                         act(`input.n.when { _ == 1 => "one", _ == 2 => "two", else => "many" }.trim()`),
		"when block head":                    act(`range(3).map(when { _ == 0 => "z", else => "n" })`),
		"uniform field access":               act(`GET(gh, "/search").retry(2).items.or([]).first().title.then(GET(gh, "/x").query).then(GET(gh, "/x").model).then(GET(gh, "/x").len).then({a: {b: 1}}.a.b)`),
		"field resets when chain":            act(`{a: 1}.when(_ != null, {x: 2}).x.when(_ == 2, 3)`),
		"paren expr step":                    act(`(input.n + 1).text().then((input.n + 2).when(_ > 10, 10))`),
		"interp field after step":            act(`[{a: "hi"}].as(items).then("{items.first().a}")`),
		"field named like effect":            act(`GET(gh, "/x").KV.SAVE.LLM.POST.one`),
		"api auth":                           block(`api "x" { base = "https://x.com", auth = basic(SKU, KEY), headers = {a: "b", c: SKU} }`),
	}
	for name, src := range ok {
		t.Run(name, func(t *testing.T) {
			if es := hard(checkSrc(t, src)); len(es) != 0 {
				t.Fatalf("want none, got %v", es)
			}
		})
	}
}

func TestCleanExample(t *testing.T) {
	t.Setenv("NOTION_KEY", "k")
	if es := checkFile(t, "testdata/clean.act"); len(es) != 0 {
		t.Fatalf("want no errors, got %v", es)
	}
}

var codeFiles = []struct{ code, where, fix string }{
	{"unknown_name", ":5:", ".as("},
	{"missing_description", ":1:", "description"},
	{"bad_name", ":1:", "do_thing"},
	{"bad_option", ":4:", "safe"},
	{"webhook_token", ":7:", "token"},
	{"type_error", ":4:", "numbers"},
}

func TestCodes(t *testing.T) {
	for _, c := range codeFiles {
		t.Run(c.code, func(t *testing.T) {
			e := find(checkFile(t, filepath.Join("testdata", c.code+".act")), c.code)
			if e == nil {
				t.Fatalf("no %s error", c.code)
			}
			if !strings.Contains(e.Where, c.where) || !strings.Contains(e.Fix, c.fix) || e.Warning {
				t.Errorf("got where=%q fix=%q warning=%v", e.Where, e.Fix, e.Warning)
			}
		})
	}
}

func TestEveryErrorHasFixAndWhere(t *testing.T) {
	for _, c := range codeFiles {
		for _, e := range checkFile(t, "testdata/"+c.code+".act") {
			if e.Fix == "" || e.Where == "" {
				t.Errorf("%s: empty fix or where in %+v", c.code, e)
			}
		}
	}
}

func TestSortedByPosition(t *testing.T) {
	es := hard(checkSrc(t, act("[nope, input.n.as(GET)]")+"webhook \"/p\" { action = one }\n"))
	var got []string
	for _, e := range es {
		got = append(got, e.Code)
	}
	if strings.Join(got, " ") != "unknown_name bad_name webhook_token" {
		t.Fatalf("got %v", es)
	}
}

func TestMissingSecretWarning(t *testing.T) {
	t.Setenv("KEY", "")
	os.Unsetenv("KEY")
	e := find(checkSrc(t, "secret KEY\n"), "missing_secret")
	if e == nil || !e.Warning || !strings.Contains(e.Fix, "KEY") {
		t.Fatalf("got %+v", e)
	}
	t.Setenv("KEY", "v")
	if find(checkSrc(t, "secret KEY\n"), "missing_secret") != nil {
		t.Fatal("set in env: no warning expected")
	}
}

func TestLoaderWarningsIncluded(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.act"), []byte(`use "./b.act"`), 0o644)
	os.WriteFile(filepath.Join(dir, "b.act"), []byte(`test "t" { expect true }`), 0o644)
	es := checkFile(t, filepath.Join(dir, "a.act"))
	if len(es) != 1 || es[0].Code != "ignored_block" || !es[0].Warning {
		t.Fatalf("got %v", es)
	}
}

func TestClosest(t *testing.T) {
	if Closest("titel", []string{"body", "title"}) != "title" || Closest("zzzzz", []string{"title"}) != "" {
		t.Fatal("closest")
	}
}

func TestZeroArgCallsDoNotPanic(t *testing.T) {
	for _, name := range append(steps.Names(steps.Effect, steps.Decision, steps.Pure, steps.Option), "basic", "one", "helper", "guard") {
		for _, chain := range []string{name + "()", "input." + "xs." + name + "()", `GET("https://x/").` + name + "()", `one(path: "p").` + name + "()"} {
			path := filepath.Join(t.TempDir(), "x.act")
			os.WriteFile(path, []byte(act(chain)), 0o644)
			p, lerrs := program.Load(path)
			if len(lerrs) > 0 {
				continue // a keyword such as or() cannot start a chain
			}
			if e := find(Check(p), "internal_error"); e != nil {
				t.Fatalf("%s: checker panicked: %v", chain, e)
			}
		}
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	e := panicError("boom")
	if e.Code != "internal_error" || e.Fix == "" || !strings.Contains(e.Message, "boom") {
		t.Fatalf("got %+v", e)
	}
}

func TestAppendixChecks(t *testing.T) {
	files, err := filepath.Glob("../parser/testdata/appendix/*.act")
	if err != nil || len(files) != 20 {
		t.Fatalf("want 20 programs, got %d %v", len(files), err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if es := hard(checkFile(t, f)); len(es) != 0 {
				t.Errorf("%v", es)
			}
		})
	}
}

func TestShortFormRules(t *testing.T) {
	two := `api "notion" { base = "https://api.notion.com" }` + "\n"
	for _, c := range []struct{ name, src, msg, fix string }{
		{"two apis", block(two + `script "s" { do { POST("/pages", {}) } }`), "gh, notion", `POST(gh, "/pages", ...)`},
		{"two apis, built tail", block(two + `script "s" { input { id: str }, do { GET("/pages/{input.id}") } }`), "gh, notion", `GET(gh, "/pages/...")`},
		{"no api", `script "s" { do { GET("/pages") } }`, "no api block", "add an api block with a base, or write the full URL"},
		{"two slashes", act(`GET("//evil.com/x")`), "start with one /", `"/items"`},
		{"scheme", act(`GET("/a?u=http://evil.com")`), "hold no scheme", `"/items"`},
	} {
		es := hard(checkSrc(t, c.src))
		if len(es) != 1 || es[0].Code != "validation_error" || !strings.Contains(es[0].Message, c.msg) || !strings.Contains(es[0].Fix, c.fix) {
			t.Errorf("%s: got %v", c.name, es)
		}
	}
	for name, src := range map[string]string{
		"short":      act(`GET("/x").then(POST("/y/{input.n}", {}))`),
		"named, two": block(two + `script "s" { do { POST(notion, "/pages", {}) } }`),
	} {
		if es := hard(checkSrc(t, src)); len(es) != 0 {
			t.Errorf("%s: %v", name, es)
		}
	}
	if es := hard(checkSrc(t, act(`GET("/x", "y")`))); find(es, "type_error") == nil {
		t.Errorf("GET takes one url: %v", es)
	}
}

// A test may call a bad path on purpose.
func TestShortFormExpectFails(t *testing.T) {
	for _, apis := range []string{"", `api "a" { base = "https://a.example" }` + "\n" + `api "b" { base = "https://b.example" }` + "\n"} {
		src := apis + `test "t" { expect GET("/x") fails "validation_error" }`
		if es := hard(checkSrc(t, src)); len(es) != 0 {
			t.Errorf("%q: %v", apis, es)
		}
	}
}

// With no block in the step's file, the fix also names one of a used file.
func TestNoAPIFixNamesAUsedBlock(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"a.act":   `use "./lib.act"` + "\n" + `script "s" { do { GET("/x") } }`,
		"lib.act": `api "b" { base = "https://b.example" }`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	es := hard(checkFile(t, filepath.Join(dir, "a.act")))
	if len(es) != 1 || !strings.Contains(es[0].Fix, `GET(b, "/x")`) {
		t.Errorf("got %v", es)
	}
}
