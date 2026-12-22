package interp

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/program"
	"github.com/toxice/actum/internal/value"
)

// load writes src to a temp file and loads it as a program.
func load(t *testing.T, src string) *program.Program {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) > 0 {
		t.Fatalf("load: %v (fix: %s)\n%s", errList[0], errList[0].Fix, src)
	}
	return p
}

// call runs action name of src with no arguments and returns the result as JSON, or the error.
func call(t *testing.T, src, name string, args *value.Object) (string, *errs.Error) {
	t.Helper()
	rt := New(load(t, src), nil)
	rt.Log = &bytes.Buffer{}
	v, err := rt.CallAction(context.Background(), name, args)
	if err != nil {
		if err.Fix == "" {
			t.Errorf("error %s has an empty fix", err.Code)
		}
		return "", err
	}
	b, merr := value.Marshal(v)
	if merr != nil {
		t.Fatal(merr)
	}
	return string(b), nil
}

func body(t *testing.T, b string) (string, *errs.Error) {
	t.Helper()
	return call(t, "action t() -> any \"d\" {\n"+b+"\n}\n", "t", nil)
}

func TestBodies(t *testing.T) {
	rows := []struct{ src, want string }{
		{`return 1 + 2 * 3`, `7`},
		{`return (1 + 2) * 3 - 4 / 2`, `7`},
		{`return 7 / 2 == 3`, `true`},
		{`return 7 / 2.0 == 3.5`, `true`},
		{`return -7 / 2`, `-3`},
		{`return 7 % 3`, `1`},
		{`return 7.5 % 2`, `!type_error`},
		{`return 1 / 0`, `!type_error`},
		{`return "a" + 1`, `!type_error`},
		{`return "a" + "b"`, `"ab"`},
		{`return [1] + [2, 3]`, `[1,2,3]`},
		{`return 1 == 1.0`, `true`},
		{`return {a: [1, {b: 2}]} == {a: [1, {b: 2}]}`, `true`},
		{`return [1, 2] == [1, 3]`, `false`},
		{`return 30s + 1m`, `"90s"`},
		{`return 1m > 30s`, `true`},
		{`let n = 3
return "n is {n}, d is {2m}, x is {null}"`, `"n is 3, d is 2m, x is null"`},
		{`let x = null
return x.a`, `!null_access`},
		{`let x = null
return x?.a ?? "dflt"`, `"dflt"`},
		{`return {a: 1}.b == null`, `true`},
		{`return [1, 2][5]`, `!index_error`},
		{`return [1, 2][1]`, `2`},
		{`return "héllo"[1]`, `"é"`},
		{`let i = 0
while true { i = i + 1 }`, `!loop_limit`},
		{`let i = 0
while i < 2000000 { i = i + 1 }
return i`, `!loop_limit`},
		{`let n = 0
for i in [1, 2, 3] { n = n + i }
return n`, `6`},
		{`let out = []
for i, x in ["a", "b"] { out = out + ["{i}{x}"] }
return out`, `["0a","1b"]`},
		{`let out = []
for k, v in {a: 1, b: 2} { out = out + [k, v] }
return out`, `["a",1,"b",2]`},
		{`try { fail("bad_input", "m", fix: "f") } catch e { return [e.code, e.message, e.fix] }`, `["bad_input","m","f"]`},
		{`try { fail("BadInput", "m") } catch e { return e.code }`, `"type_error"`},
		{`try { return null.x } catch e { return e.code }`, `"null_access"`},
		{`let r = 0
try { r = 1 } catch e { r = 2 }
return r`, `1`},
		{`fail("no_good", "nope")`, `!no_good`},
		{`x = 1`, `!unknown_name`},
		{`let x = 1
x = x + 1
return x`, `2`},
		{`let r = {a: [1, 2]}
r.a[0] = 9
r.b = "n"
return r`, `{"a":[9,2],"b":"n"}`},
		{`let r = [1]
r[3] = 1`, `!index_error`},
		{`return [3, 1, 2].map((x) => x * 2) |> len()`, `!unknown_name`},
		{`let add = (a, b) => a + b
return 1 |> add(2)`, `3`},
		{`let k = 10
let addk = (x) => x + k
k = 20
return addk(1)`, `21`},
		{`let mk = (n) => (x) => x + n
return mk(5)(1)`, `6`},
		{`let f = (x) => { if x > 1 { return "big" }
return "small" }
return [f(1), f(2)]`, `["small","big"]`},
		{`return "שלום".len() == 4`, `true`},
		{`return "שלום".len()`, `4`},
		{`return "abc" as str`, `"abc"`},
		{`return "12" as int`, `!validation_error`},
		{`return [1, 2.0] as list<float>`, `[1,2]`},
		{`return 5 as int`, `5`},
		{`return not true or true`, `true`},
		{`return 1 and true`, `!type_error`},
		{`if 1 { return 1 }`, `!type_error`},
		{`return par([1, 2, 3], (x) => x * 2, limit: 2) == [2, 4, 6]`, `true`},
		{`return par([1, 2, 3, 4], (x) => x + 1)`, `[2,3,4,5]`},
		{`return par([1, 2, 3], (x) => null.a, limit: 1)`, `!null_access`},
		{`return par([1, 2, 3], (x) => { if x == 2 { fail("boom", "two") }
return x })`, `!boom`},
		{`return uuid().len()`, `36`},
		{`return json.parse("\{\"b\": 1, \"a\": [1.5, true, null, \"é\"]}")`, `{"b":1,"a":[1.5,true,null,"é"]}`},
		{`return json.parse("[1")`, `!validation_error`},
		{`return json.parse("1 2")`, `!validation_error`},
		{`return json.stringify({a: 1, b: [2s]})`, `"{\"a\":1,\"b\":[\"2s\"]}"`},
		{`return json.stringify({a: 1}, pretty: true)`, `"{\n  \"a\": 1\n}"`},
		{`return time.add("2026-12-19T10:00:00Z", 90m)`, `"2026-12-19T11:30:00Z"`},
		{`return time.format("2026-12-19T10:05:07Z", "YYYY-MM-DD HH:mm:ss")`, `"2026-12-19 10:05:07"`},
		{`return time.format("2026-12-19", "02/01/2006")`, `"19/12/2026"`},
		{`return time.parse("2026-12-19 10:00:00")`, `"2026-12-19T10:00:00Z"`},
		{`return time.parse("soon")`, `!validation_error`},
		{`return time.now().len() > 10`, `true`},
		{`return env("ACTUM_SURELY_UNSET_VAR", "dflt")`, `"dflt"`},
		{`log("hi", {n: 1})
return 1`, `1`},
		{`return nope(1)`, `!unknown_name`},
		{`return json.nope(1)`, `!unknown_name`},
		{`return http.get("x")`, `!validation_error`},
		{`return run("ls")`, `!permission_denied`},
		{`return [1].nope()`, `!unknown_name`},
		{`return [1].len(2)`, `!type_error`},
		{`return null.len()`, `!null_access`},
		{`return 5.len()`, `!unknown_name`},
		{`return 5.type_name()`, `"int"`},
		{`return [].type_name()`, `"list"`},
		{`return {a: 1}.to_json()`, `"{\"a\":1}"`},
		{`return "x".to_json()`, `"\"x\""`},
	}
	for _, r := range rows {
		got, err := body(t, r.src)
		if strings.HasPrefix(r.want, "!") {
			if err == nil || err.Code != r.want[1:] {
				t.Errorf("%s\n  want error %s, got %q %v", r.src, r.want[1:], got, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s\n  unexpected error %v (fix: %s)", r.src, err, err.Fix)
		} else if got != r.want {
			t.Errorf("%s\n  got  %s\n  want %s", r.src, got, r.want)
		}
	}
}

func TestPipeAndFns(t *testing.T) {
	src := `
server t "d"
let BASE = 100
let LIMIT = BASE * 2
fn double(x: int) -> int { return x * 2 }
fn add(x: int, y: int) -> int { return x + y }
fn bad() -> int { return "x" }
fn forever(n: int) -> int { return forever(n + 1) }
action piped() -> int "d" { return 5 |> double() |> add(1) }
action consts() -> int "d" { return LIMIT }
action setconst() -> null "d" { BASE = 1 }
action badret() -> int "d" { return "x" }
action badfn() -> int "d" { return bad() }
action deep() -> int "d" { return forever(0) }
action passfn() -> any "d" { return [1, 2].map(double) }
`
	for name, want := range map[string]string{"piped": "11", "consts": "200", "passfn": "[2,4]"} {
		got, err := call(t, src, name, nil)
		if err != nil || got != want {
			t.Errorf("%s: got %s %v want %s", name, got, err, want)
		}
	}
	for name, code := range map[string]string{"setconst": "type_error", "badret": "validation_error", "badfn": "validation_error", "deep": "loop_limit", "nosuch": "unknown_name"} {
		if _, err := call(t, src, name, nil); err == nil || err.Code != code {
			t.Errorf("%s: want %s got %v", name, code, err)
		}
	}
}

func TestActions(t *testing.T) {
	src := `
action greet(name: str, times: int = 2, tag: str? "t") -> str "d" {
  return "{name}x{times}"
}
action caller() -> any "d" {
  return [greet("a"), greet("b", times: 3), greet(name: "c", tag: "z")]
}
action wrong() -> any "d" { return greet(1) }
action missing() -> any "d" { return greet() }
action extra() -> any "d" { return greet("a", nope: 1) }
action inner() -> int "d" timeout 20ms { while true { let x = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((y) => y * 2) } }
action outer() -> any "d" {
  try { return inner() } catch e { return "caught " + e.code }
}
action spin() -> int "d" timeout 50ms { while true { let x = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((y) => y * 2) } }
action slowouter() -> int "d" timeout 50ms { return inner() }
`
	o := value.NewObject()
	o.Set("name", "hey")
	if got, err := call(t, src, "greet", o); err != nil || got != `"heyx2"` {
		t.Errorf("default not applied: %s %v", got, err)
	}
	if got, err := call(t, src, "caller", nil); err != nil || got != `["ax2","bx3","cx2"]` {
		t.Errorf("caller: %s %v", got, err)
	}
	for name, code := range map[string]string{"wrong": "validation_error", "missing": "validation_error", "extra": "unknown_name", "spin": "timeout", "slowouter": "timeout"} {
		if _, err := call(t, src, name, nil); err == nil || err.Code != code {
			t.Errorf("%s: want %s got %v", name, code, err)
		}
	}
	if got, err := call(t, src, "outer", nil); err != nil || got != `"caught timeout"` {
		t.Errorf("a nested action's timeout must be catchable: %s %v", got, err)
	}
	bad := value.NewObject()
	bad.Set("name", 5)
	if _, err := call(t, src, "greet", bad); err == nil || err.Code != "validation_error" {
		t.Errorf("bad arg type: %v", err)
	}
}

func TestPanicBecomesInternalError(t *testing.T) {
	anyMethods["boom"] = method{0, 0, func(*frame, any, []any) (any, *errs.Error) { panic("kaboom") }}
	defer delete(anyMethods, "boom")
	if _, err := body(t, `return [1].boom()`); err == nil || err.Code != "internal_error" {
		t.Errorf("method panic: %v", err)
	}
	if _, err := body(t, `return par([1, 2], (x) => x.boom())`); err == nil || err.Code != "internal_error" {
		t.Errorf("panic inside par: %v", err)
	}
}

func TestSecretsAndScrub(t *testing.T) {
	p := load(t, `
secret API_KEY
secret MISSING_ONE
action show() -> str "d" { return "{API_KEY}" }
action leaks() -> any "d" { fail("oops", "key is s3cr3t-value here") }
action need() -> any "d" { return MISSING_ONE }
action logs() -> null "d" { log("using s3cr3t-value", {k: API_KEY}) }
`)
	rt := New(p, nil)
	var logbuf bytes.Buffer
	rt.Log = &logbuf
	rt.Secrets["API_KEY"] = "s3cr3t-value"
	if v, err := rt.CallAction(context.Background(), "show", nil); err != nil || v != "***" {
		t.Errorf("show: %v %v", v, err)
	}
	if _, err := rt.CallAction(context.Background(), "leaks", nil); err == nil || strings.Contains(err.Message, "s3cr3t") {
		t.Errorf("leaks: %v", err)
	}
	if _, err := rt.CallAction(context.Background(), "need", nil); err == nil || err.Code != "missing_secret" {
		t.Errorf("need: %v", err)
	}
	if _, err := rt.CallAction(context.Background(), "logs", nil); err != nil {
		t.Fatal(err)
	}
	if out := logbuf.String(); strings.Contains(out, "s3cr3t") || !strings.Contains(out, `"message":"using ***"`) || strings.Count(out, "\n") != 1 {
		t.Errorf("log line: %q", out)
	}
}

func TestRunScriptAndCallValue(t *testing.T) {
	p := load(t, "let a = 2\nlet b = a * 21\nlet f = (x) => x + b\nreturn f(0)\n")
	rt := New(p, nil)
	v, err := rt.RunScript(context.Background(), p.Entry)
	if err != nil || v != int64(42) {
		t.Fatalf("script: %v %v", v, err)
	}
	p2 := load(t, "action twice(x: int) -> int \"d\" { return x * 2 }\nlet n = 1\n")
	rt2 := New(p2, nil)
	fn, _ := rt2.CallAction(context.Background(), "twice", func() *value.Object { o := value.NewObject(); o.Set("x", int64(4)); return o }())
	if fn != int64(8) {
		t.Fatalf("twice = %v", fn)
	}
	got, err := rt2.CallValue(context.Background(), &value.Func{Name: "twice", Kind: "action", Params: []string{"x"}, Body: p2.Actions["twice"]}, []any{int64(5)})
	if err != nil || got != int64(10) {
		t.Fatalf("CallValue = %v %v", got, err)
	}
	if _, err := rt2.CallValue(context.Background(), "nope", nil); err == nil || err.Code != "type_error" {
		t.Fatalf("CallValue on a str: %v", err)
	}
}

func TestExpect(t *testing.T) {
	if _, err := body(t, "expect 1 == 2"); err == nil || err.Code != "expect_failed" {
		t.Errorf("expect: %v", err)
	}
	if got, err := body(t, "expect 1 == 1\nreturn 1"); err != nil || got != "1" {
		t.Errorf("expect ok: %s %v", got, err)
	}
}

func TestActionsTakeDataNotFunctions(t *testing.T) {
	src := "action take(xs: any) -> int \"d\" { return 1 }\naction viaList() -> int \"d\" { return take([(x) => x]) }\naction viaRecord() -> int \"d\" { return take({f: (x) => x}) }\naction ok() -> int \"d\" { return take([1, {a: 2}]) }\n"
	for _, name := range []string{"viaList", "viaRecord"} {
		if _, err := call(t, src, name, nil); err == nil || err.Code != "type_error" || !strings.Contains(err.Fix, "data, not functions") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if out, err := call(t, src, "ok", nil); err != nil || out != "1" {
		t.Errorf("ok: %v %v", out, err)
	}
}
