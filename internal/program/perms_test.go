package program

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const permsHead = `secret KEY
api "gh" { base = "https://api.github.com/v3" }
mcp "files" { stdio = "x" }
`

// action loads one action "a" with the given body and whatever else is declared.
func action(t *testing.T, body, rest string) *Program {
	t.Helper()
	p, es := load(t, map[string]string{"a.act": permsHead + "action \"a\" { do { " + body + " } }\n" + rest})
	if len(es) != 0 {
		t.Fatalf("%s: %v", body, es)
	}
	return p
}

func TestInferPermissions(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`GET("https://api.x.com/{input.p}")`, "net api.x.com"},
		{`GET("https://api.x.com")`, "net api.x.com"},
		{`GET("https://API.x.com:8443/a")`, "net api.x.com"},
		{`GET("https://api.x.com{input.p}")`, ""},
		{`GET("https://{input.h}/a")`, ""},
		{`GET("https://api.x.com?q={input.p}")`, ""},
		{`GET(input.u)`, ""},
		{`GET(gh, "/repos")`, "net api.github.com"},
		{`POST(gh, "/repos", {})`, "net api.github.com"},
		{`ASK("https://h.example", "m")`, "net h.example"},
		{`ASK("dana/planner/ask_calendar", "m")`, "peer dana"},
		{`ASK("dana/{input.p}", "m")`, "peer dana"},
		{`ASK("dana{input.p}", "m")`, ""},
		{`ASK("dana/x", "m")`, ""},
		{`ASK(input.u, "m")`, ""},
		{`GRPC("grpcs://h.example:443/p.S/M", {})`, "net h.example"},
		{`RUN("git", [])`, "run git"},
		{`RUN(input.x, [])`, ""},
		{`RUN("git{input.x}", [])`, ""},
		{`READ("./docs/{input.p}")`, "read ./docs"},
		{`READ("./docs/a-{input.p}")`, "read ./docs"},
		{`READ(".\\docs\\{input.p}")`, "read ./docs"},
		{`READ("a-{input.p}")`, ""},
		{`READ("/{input.p}")`, ""},
		{`READ("/a/../{input.p}")`, ""},
		{`READ("C:/{input.p}")`, ""},
		{`READ("/")`, ""},
		{`READ(input.p)`, ""},
		{`WRITE("./out/a.txt", "x")`, "write ./out/a.txt"},
		{`TOOL("files/read", {})`, "mcp files"},
		{`TOOL("files/{input.t}", {})`, "mcp files"},
		{`TOOL("{input.s}/read", {})`, ""},
		{`KV("a", 1)`, "store"},
		{`SAVE("a")`, "store"},
		{`LLM("x")`, "llm"},
		{`then(GET("https://a.example/"))`, "net a.example"},
		{`input.xs.map(GET("https://a.example/{_}"))`, "net a.example"},
		{`when(_ == 1, GET("https://a.example/"))`, "net a.example"},
		{`{k: GET("https://a.example/")}`, "net a.example"},
		{`[GET("https://a.example/")]`, "net a.example"},
		{`GET(gh, "/a").catch(GET("https://b.example/"))`, "net api.github.com,net b.example"},
		{`LOG("n={input.n}")`, ""},
		{`LOG("x").header("a", LLM("x"))`, "llm"},
		{`FAIL("c", "m", fix: LLM("x"))`, "llm"},
		{`then(not LLM("x") or GET("https://a.example/") == 1)`, "llm,net a.example"},
	} {
		p := action(t, c.body, "")
		got := p.PermissionList(p.Actions["a"])
		var want []string
		if c.want != "" {
			want = splitComma(c.want)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", c.body, got, want)
		}
	}
}

func splitComma(s string) []string {
	var out []string
	for i, j := 0, 0; j <= len(s); j++ {
		if j == len(s) || s[j] == ',' {
			out, i = append(out, s[i:j]), j+1
		}
	}
	return out
}

func TestPermissionsSet(t *testing.T) {
	p := action(t, `READ("./docs/{input.p}").then(WRITE("./out/a.txt", _)).then(READ("./in.txt")).then(RUN("git", []))`, "")
	a := p.Actions["a"]
	s := p.Permissions(a)
	at := func(rel string) string { return filepath.Join(p.Dir, filepath.FromSlash(rel)) }
	for _, rel := range []string{"docs/x/y.md", "out/a.txt", "in.txt"} {
		if !s.CanRead(at(rel)) {
			t.Errorf("cannot read %s", rel)
		}
	}
	// a literal path allows exactly that file, not what a longer path would reach under it
	for _, rel := range []string{"in.txt/more", "out/b.txt", "docs/../secret", "other"} {
		if s.CanRead(at(rel)) {
			t.Errorf("can read %s", rel)
		}
	}
	if !s.CanWrite(at("out/a.txt")) || s.CanWrite(at("out/a.txt/x")) || s.CanWrite(at("docs/x")) || !s.Cmd("git") || s.Host("x") || s.LLM || s.Store {
		t.Errorf("set %+v", s)
	}
}

func TestAllowAddsPermissions(t *testing.T) {
	p, es := load(t, map[string]string{"a.act": `use "./sub/b.act"`, "sub/b.act": `
action "a" {
  allow { net = ["*.x.io"], run = ["git"], read = ["./d"] }
  do { GET(input.u).then(READ("./in/{_}")) }
}`})
	if len(es) != 0 {
		t.Fatal(es)
	}
	a := p.Actions["a"]
	if got, want := p.PermissionList(a), []string{"net *.x.io", "read ./d", "read ./in", "run git"}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	s := p.Permissions(a)
	// relative paths are relative to the file that holds the action
	if !s.Host("a.x.io") || !s.Cmd("git") || !s.CanRead(filepath.Join(p.Dir, "sub", "in", "f")) || s.CanRead(filepath.Join(p.Dir, "in", "f")) {
		t.Errorf("set %+v", s)
	}
}

func TestCallsAndReadOnly(t *testing.T) {
	for _, c := range []struct {
		body, rest string
		want       bool
	}{
		{`KV("a")`, "", true},
		{`GET("https://x/").then(LLM("y"))`, "", true},
		{`SAVE("a")`, "", false},
		{`POST("https://x/", 1)`, "", false},
		{`PUT("https://x/", 1)`, "", false},
		{`PATCH("https://x/", 1)`, "", false},
		{`DELETE("https://x/")`, "", false},
		{`TOOL("files/x", {})`, "", false},
		{`RUN("git", [])`, "", false},
		{`WRITE("a", "b")`, "", false},
		{`GRPC("grpcs://h:443/p.S/M", {})`, "", false},
		{`ASK("https://h", "m")`, "", false},
		{`keep()`, `script "keep" { do { SAVE("a") } }`, false},
		{`xs.map(one(n: _))`, `script "one" { do { two() } }` + "\n" + `action "two" { do { SAVE("a") } }`, false},
		{`one()`, `script "one" { do { a() } }`, true},
		{`one()`, `script "one" { do { a().then(SAVE("x")) } }`, false},
	} {
		p := action(t, c.body, c.rest)
		if got := p.ReadOnly(p.Actions["a"]); got != c.want {
			t.Errorf("%s %s: got %v", c.body, c.rest, got)
		}
	}
	p := action(t, `one().then(two(n: one())).then(h()).trim()`, "script \"one\" { do { 1 } }\naction \"two\" { do { 1 } }\nhook \"h\" { do { 1 } }")
	if got := p.Calls(p.Actions["a"]); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("calls %v", got)
	}
}

func TestLimit(t *testing.T) {
	for _, c := range []struct {
		body string
		want time.Duration
	}{
		{`GET("u")`, time.Minute},
		{`ASK("u", "m").timeout(2m)`, 2 * time.Minute},
		{`GET("u").timeout(30s).retry(3)`, 2 * time.Minute},
		{`GET("u").timeout(40s).then(POST("u", _).retry(1, safe).timeout(25s))`, 90 * time.Second},
		{`GET("u").timeout(5s)`, time.Minute},
		{`GET("u").timeout(1d).retry(999999999999)`, 1<<63 - 1},
	} {
		p := action(t, c.body, "")
		if got := p.Limit(p.Actions["a"]); got != c.want {
			t.Errorf("%s: %v, want %v", c.body, got, c.want)
		}
	}
	p, _ := load(t, map[string]string{"a.act": `action "a" { timeout = 20s, do { ASK("u", "m").timeout(2m) } }`})
	if got := p.Limit(p.Actions["a"]); got != 20*time.Second {
		t.Errorf("explicit timeout: %v", got)
	}
}

func TestSignature(t *testing.T) {
	p, es := load(t, map[string]string{"a.act": `type Row = {n: int}
action "a" {
  description = """Do  a
thing"""
  input { q: str "Q", n: int = 3 }
  output = list<Row>
  do { RUN("git", []).then(GET("https://x.com/")) }
}
script "s" { do { 1 } }`})
	if len(es) != 0 {
		t.Fatal(es)
	}
	want := "a(q: str, n: int = ...) -> list<{n: int}>  // Do a thing  [net x.com] [run git] [unrestricted]"
	if got := p.Signature(p.Actions["a"]); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := p.Signature(p.Actions["s"]); got != "s()" {
		t.Errorf("got %s", got)
	}
}

// A path written in the code uses the api block of the step's own file, and gets its host.
func TestShortFormPermissions(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`GET("/repos")`, "net api.github.com"},
		{`POST("/repos/{input.p}", {})`, "net api.github.com"},
		{`GET("{input.p}")`, ""},
		{`GET(input.p)`, ""},
	} {
		p := action(t, c.body, "")
		var want []string
		if c.want != "" {
			want = splitComma(c.want)
		}
		if got := p.PermissionList(p.Actions["a"]); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", c.body, got, want)
		}
	}
}

func TestShortFormUsesTheStepsOwnFile(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": `use "./b.act"
api "mine" { base = "https://mine.example" }
script "here" { do { GET("/x") } }`,
		"b.act": `api "theirs" { base = "https://theirs.example" }
script "there" { do { GET("/x") } }`,
		"c.act": `api "other" { base = "https://other.example" }`,
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	for name, want := range map[string]string{"here": "net mine.example", "there": "net theirs.example"} {
		if got := p.PermissionList(p.Actions[name]); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: got %v, want %s", name, got, want)
		}
	}
	// an api of a used file is not the file's own
	p, es = load(t, map[string]string{
		"a.act": `use "./b.act"
script "here" { do { GET("/x") } }`,
		"b.act": `api "theirs" { base = "https://theirs.example" }`,
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	if got := p.PermissionList(p.Actions["here"]); len(got) != 0 {
		t.Errorf("used api: got %v", got)
	}
}
