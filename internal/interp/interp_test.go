package interp

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/parser"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/value"
)

// fakeHost gives the environment; every other call panics, which the runtime turns into internal_error.
type fakeHost struct {
	host.Host
	env map[string]string
}

func (h fakeHost) Getenv(n string) (string, bool) { v, ok := h.env[n]; return v, ok }

// load writes src to a temp file and loads it as a program.
func load(t *testing.T, src string) *program.Program {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return loadFile(t, path)
}

func loadFile(t *testing.T, path string) *program.Program {
	t.Helper()
	p, errList := program.Load(path)
	if len(errList) > 0 {
		t.Fatalf("load: %v (fix: %s)", errList[0], errList[0].Fix)
	}
	return p
}

func newRT(t *testing.T, src string, h host.Host) *Runtime {
	t.Helper()
	rt := New(load(t, src), h)
	rt.Log = &bytes.Buffer{}
	t.Cleanup(func() { rt.Close() })
	return rt
}

// obj parses a JSON object; "" is nil.
func obj(t *testing.T, s string) *value.Object {
	t.Helper()
	if s == "" {
		return nil
	}
	v, err := value.Unmarshal([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*value.Object)
}

func result(t *testing.T, v any, err *errs.Error) string {
	t.Helper()
	if err != nil {
		if err.Fix == "" {
			t.Errorf("error %s has an empty fix", err.Code)
		}
		return "!" + err.Code
	}
	b, merr := value.Marshal(v)
	if merr != nil {
		t.Fatal(merr)
	}
	return string(b)
}

// call runs one action of src and gives the result as JSON, or "!code".
func call(t *testing.T, rt *Runtime, name, args string) string {
	t.Helper()
	v, err := rt.Call(context.Background(), name, obj(t, args))
	return result(t, v, err)
}

// one is an action t with no input whose do block is chain.
func one(chain string) string {
	return "action \"t\" {\n description = \"d\"\n output = any\n do {\n" + chain + "\n }\n}\n"
}

// noop is a script, so a map that calls it runs its items in parallel.
const noop = "script \"noop\" { do { _ } }\n"

// stub replaces one effect for the length of a test.
func stub(t *testing.T, name string, fn func(*frame, *ast.Step) (any, *errs.Error)) {
	old, had := effects[name]
	effects[name] = fn
	t.Cleanup(func() {
		if delete(effects, name); had {
			effects[name] = old
		}
	})
}

type row struct{ chain, want string }

func runRows(t *testing.T, header string, rows []row) {
	t.Helper()
	for _, r := range rows {
		if got := call(t, newRT(t, header+one(r.chain), nil), "t", ""); got != r.want {
			t.Errorf("%s\n  got  %s\n  want %s", r.chain, got, r.want)
		}
	}
}

func TestPureSteps(t *testing.T) {
	runRows(t, "type R = {a: int}\n", []row{
		{`then(1 + 2 * 3)`, `7`},
		{`then(7 / 2.0)`, `3.5`},
		{`then(-7 / 2)`, `-3`},
		{`then(7.5 % 2)`, `!type_error`},
		{`then(1 / 0)`, `!type_error`},
		{`then("a" + "b")`, `"ab"`},
		{`then([1] + [2, 3])`, `[1,2,3]`},
		{`then("a" + 1)`, `!type_error`},
		{`then([1] + {a: 1})`, `!type_error`},
		{`then(30s + 1m)`, `"90s"`},
		{`then(1 == 1.0)`, `true`},
		{`then({a: [1, {b: 2}]} != {a: [1, {b: 2}]})`, `false`},
		{`then(not false)`, `true`},

		{`5.tap([_])`, `5`},
		{`5.as(x).then(x + 1)`, `6`},
		{`5.when(_ > 3, "big")`, `"big"`},
		{`5.when(_ < 3, "small")`, `5`},
		{`{a: 1}.check(R)`, `{"a":1}`},
		{`{a: "1"}.check(R)`, `!validation_error`},
		{`null.check(int?)`, `null`},

		{`[1, 2, 3].map(_ * 2)`, `[2,4,6]`},
		{`[].map(_ * 2)`, `[]`},
		{`null.map(_)`, `!type_error`},
		{`range(5).filter(_ % 2 == 0)`, `[0,2,4]`},
		{`[].filter(true)`, `[]`},
		{`[1].filter(_)`, `!type_error`},
		{`[1, 2, 3].find(_ > 1)`, `2`},
		{`[1].find(_ > 1)`, `null`},
		{`[1].find(null)`, `!type_error`},
		{`[1, 2].any(_ == 2)`, `true`},
		{`[].any(true)`, `false`},
		{`[1, 2].all(_ > 0)`, `true`},
		{`[].all(false)`, `true`},
		{`[1].all(_)`, `!type_error`},
		{`["b", "a", "B", "é", "z"].sort_by(_)`, `["B","a","b","z","é"]`},
		{`["x", 2, true, null, 1.5, false].sort_by(_)`, `[null,false,true,1.5,2,"x"]`},
		{`[{k: 2, n: "a"}, {k: 1, n: "b"}, {k: 2, n: "c"}, {k: 1, n: "d"}].sort_by(_.k).map(_.n)`, `["b","d","a","c"]`},
		{`[{}, []].sort_by(_)`, `!type_error`},
		{`[1, 2].reverse()`, `[2,1]`},
		{`[].reverse()`, `[]`},
		{`[1, 2].first()`, `1`},
		{`[].first()`, `null`},
		{`[1, 2].last()`, `2`},
		{`[].last()`, `null`},
		{`[1, 2, 3].last(2)`, `[2,3]`},
		{`[1].last(5)`, `[1]`},
		{`[1, 2, 3].take(2)`, `[1,2]`},
		{`[1].take(5)`, `[1]`},
		{`[1].take(-1)`, `!type_error`},
		{`"héllo".len()`, `5`},
		{`[1, 2].len()`, `2`},
		{`{a: 1}.len()`, `1`},
		{`5.then(_.len())`, `!type_error`},
		{`[1, 2, 3].sum()`, `6`},
		{`[1, 0.5].sum()`, `1.5`},
		{`[].sum()`, `0`},
		{`["a"].sum()`, `!type_error`},
		{`[3, 1, 2].min()`, `1`},
		{`[3, 1, 2].max()`, `3`},
		{`["b", "a"].min()`, `"a"`},
		{`[].min()`, `null`},
		{`[].max()`, `null`},
		{`[1, "a"].max()`, `!type_error`},
		{`[1, 2, 1.0, "1", {a: 1, b: 2}, {b: 2, a: 1}].unique()`, `[1,2,"1",{"a":1,"b":2}]`},
		{`[].unique()`, `[]`},
		{`[1].append(2)`, `[1,2]`},
		{`[].append(null)`, `[null]`},
		{`"x".append(1)`, `!type_error`},
		{`[1, "a", null, 2s].join("-")`, `"1-a-null-2s"`},
		{`[].join(",")`, `""`},
		{`range(3)`, `[0,1,2]`},
		{`range(0)`, `[]`},
		{`range(-1)`, `!type_error`},

		{`{items: [{name: "a"}]}.get("items.0.name")`, `"a"`},
		{`{items: null}.get("items.0.name")`, `null`},
		{`{items: [1]}.get("items.9")`, `null`},
		{`null.get("a")`, `null`},
		{`{a: 1, b: 2, c: 3}.pick("c", "a", "z")`, `{"a":1,"c":3}`},
		{`{a: 1}.pick("z")`, `{}`},
		{`{a: 1, b: 2}.omit("a")`, `{"b":2}`},
		{`{a: 1, b: 2}.merge({b: 3, c: 4})`, `{"a":1,"b":3,"c":4}`},
		{`{a: 1}.merge(1)`, `!type_error`},
		{`{b: 1, a: 2}.keys()`, `["b","a"]`},
		{`{}.values()`, `[]`},
		{`{b: 1, a: 2}.values()`, `[1,2]`},
		{`[1].keys()`, `!type_error`},

		{`null.or(2)`, `2`},
		{`false.or(FAIL("no", "must not run"))`, `false`},
		{`"\{\"b\":1,\"a\":[1.5,null]}".json()`, `{"b":1,"a":[1.5,null]}`},
		{`"[1".json()`, `!validation_error`},
		{`5.then(_.json())`, `!type_error`},
		{`{a: [2s]}.text()`, `"{\"a\":[\"2s\"]}"`},
		{`"a\"b".text()`, `"a\"b"`},
		{`"  a ".trim()`, `"a"`},
		{`"Ab".lower()`, `"ab"`},
		{`"Ab".upper()`, `"AB"`},
		{`null.trim()`, `!type_error`},
		{`" a  b\n c ".split()`, `["a","b","c"]`},
		{`"".split()`, `[]`},
		{`"a,,b".split(",")`, `["a","","b"]`},
		{`"hé".split("")`, `["h","é"]`},
		{`"abc".contains("b")`, `true`},
		{`[1, {a: 2}].contains({a: 2})`, `true`},
		{`"abc".contains(1)`, `!type_error`},
		{`"abc".starts_with("ab")`, `true`},
		{`"abc".ends_with("ab")`, `false`},
		{`"git push --force".matches("rm -rf|push --force")`, `true`},
		{`"abc".matches("^b")`, `false`},
		{`"(".as(p).then("x".matches(p))`, `!validation_error`},
		{`"a.a".replace(".", "-")`, `"a-a"`},
		{`"a".replace(1, "b")`, `!type_error`},

		{`{d: 2m, z: null, l: [1]}.as(r).then("n is {r.d}, {r.z}, {r.l}")`, `"n is 2m, null, [1]"`},
		{`[1, 2].as(xs).then("{xs.len()} of {xs}")`, `"2 of [1,2]"`},
		{`FAIL("bad_thing", "m", fix: "f")`, `!bad_thing`},
		{`FAIL("BadThing", "m")`, `!type_error`},
	})
}

// The table of design 5.2b.
func TestNullRules(t *testing.T) {
	runRows(t, "", []row{
		{`[].first()`, `null`}, {`[].last()`, `null`}, {`[].min()`, `null`}, {`[].max()`, `null`},
		{`[].sum()`, `0`},
		{`{args: {}}.as(x).then(x.args.command)`, `null`},
		{`null.as(task).then(task.id)`, `!null_access`},
		{`null.get("id")`, `null`},
		{`then(null == null and 1 != null)`, `true`},
		{`then(null < 1)`, `!type_error`},
		{`then(null >= 1)`, `!type_error`},
		{`then(null + 1)`, `!type_error`},
		{`then(1 - null)`, `!type_error`},
		{`then(null * 1)`, `!type_error`},
		{`then(null / 1)`, `!type_error`},
		{`null.or("x")`, `"x"`},
		{`null.as(x).then(x or true)`, `!type_error`},
	})
}

func TestErrorWhereIsTheStep(t *testing.T) {
	rt := newRT(t, "action \"t\" {\n description = \"d\"\n output = any\n do {\n  [1]\n    .map(_ + \"a\")\n }\n}\n", nil)
	_, err := rt.Call(context.Background(), "t", nil)
	if err == nil || err.Where != "t.act:6:10" {
		t.Fatalf("got %+v", err)
	}
	rt = newRT(t, one(`then(1)
      .FAIL("x", "y")`), nil)
	if _, err = rt.Call(context.Background(), "t", nil); err == nil || err.Where != "t.act:6:8" || err.Fix == "" {
		t.Fatalf("got %+v", err)
	}
}

func TestScopes(t *testing.T) {
	// _ starts as input, and as {} without one
	rt := newRT(t, `action "in" { description = "d", input { a: int "a" }, output = any, do { then(_.a + input.a) } }
action "none" { description = "d", output = any, do { then([_, input]) } }`, nil)
	if got := call(t, rt, "in", `{"a":2}`); got != `4` {
		t.Errorf("_ is input: %s", got)
	}
	if got := call(t, rt, "none", ""); got != `[{},{}]` {
		t.Errorf("no input: %s", got)
	}
	runRows(t, "", []row{
		// each map item has its own names
		{`range(50).map(_.as(x).then([x, _]).then(x))` + `.sum()`, `1225`},
		// a nested chain may reuse an outer name, and the outer value stays
		{`1.as(x).then(2.as(x).then(x)).as(y).then([x, y])`, `[1,2]`},
		{`1.as(x).tap(2.as(x)).then(x)`, `1`},
		{`[5].as(x).map(_.as(x).then(x)).then(x)`, `[5]`},
		// tap keeps _, then replaces it
		{`5.tap(then(_ + 1))`, `5`},
		{`5.then(_ + 1)`, `6`},
		// and/or stop at the first answer
		{`then(false and FAIL("boom", "m"))`, `false`},
		{`then(true or FAIL("boom", "m"))`, `true`},
		{`then(true and FAIL("boom", "m"))`, `!boom`},
		{`then(false or 1)`, `!type_error`},
		{`then(1 and true)`, `!type_error`},
		{`then(not 1)`, `!type_error`},
		// a step never changes a value that is already named
		{`[2, 1].as(x).tap(append(3)).tap(sort_by(_)).tap(reverse()).then(x)`, `[2,1]`},
		{`{a: 1}.as(r).tap(merge({a: 2})).tap(omit("a")).then(r)`, `{"a":1}`},
		{`[1, 2, 3].take(2).as(x).then(x.append(9)).then(x)`, `[1,2]`},
		// parallel items cannot touch a shared value
	})
	// parallel items cannot touch a shared value
	runRows(t, noop, []row{
		{`[0].append(1).as(base).then(range(20).map(_.as(i).then(base.append(i)).tap(noop())).map(_.last()).sum().then([_, base]))`, `[190,[0,1]]`},
	})
}

func TestWhen(t *testing.T) {
	runRows(t, "", []row{
		{`2.when(_ > 1, "first", _ > 0, "second")`, `"first"`},
		{`2.when(_ > 5, "first", _ > 0, _ + 1, else: "other")`, `3`}, // every condition and value sees the same _
		{`2.when(_ > 5, "first", else: _ * 10)`, `20`},
		{`2.when(_ > 5, "first", _ > 4, "second")`, `2`},
		{`2.when(true, "a", FAIL("boom", "m"), "b")`, `"a"`}, // nothing after the match runs
		{`2.when(_, 1)`, `!type_error`},
		{`2.when(_ > 5, 1, null, 2)`, `!type_error`},
	})
}

func TestMapErrors(t *testing.T) {
	var started []string
	stub(t, "LOG", func(f *frame, _ *ast.Step) (any, *errs.Error) {
		started = append(started, toStr(f.it)) // no lock: limit(1) runs one item at a time
		return f.it, nil
	})
	const chain = `range(8).map(tap(LOG("i")).when(_ == 2 or _ == 5, FAIL("item_{_}", "item failed")))`
	if got := call(t, newRT(t, one(chain+`.limit(1)`), nil), "t", ""); got != "!item_2" {
		t.Fatalf("got %s", got)
	}
	if s := strings.Join(started, " "); s != "0 1 2" {
		t.Errorf("started %q: no item may start after the failure", s)
	}
	// in parallel the lowest index still wins, also when a later item fails first
	runRows(t, noop, []row{
		{`range(8).map(tap(noop()).when(_ == 2, range(100000).len().then(FAIL("item_2", "m")), _ == 5, FAIL("item_5", "m")))`, `!item_2`},
		{`range(3).map(noop()).limit(0)`, `!type_error`},
	})
}

func TestMapOrder(t *testing.T) {
	got := call(t, newRT(t, noop+one(`range(200).map(tap(noop()).then(_ * 2))`), nil), "t", "")
	if !strings.HasPrefix(got, "[0,2,4,6,8,") || !strings.HasSuffix(got, ",396,398]") {
		t.Fatalf("got %s", got)
	}
}

// A map that stops early waits for the items already running.
func TestMapWaitsForRunningItems(t *testing.T) {
	var running, done atomic.Int32
	stub(t, "LOG", func(f *frame, _ *ast.Step) (any, *errs.Error) {
		if f.it == int64(0) {
			for running.Load() == 0 {
				time.Sleep(time.Millisecond)
			}
			return nil, errs.New("boom", "m", "f")
		}
		running.Add(1)
		time.Sleep(50 * time.Millisecond)
		done.Add(1)
		return f.it, nil
	})
	if got := call(t, newRT(t, one(`range(4).map(LOG("i"))`), nil), "t", ""); got != "!boom" {
		t.Fatal(got)
	}
	if running.Load() != done.Load() {
		t.Fatalf("%d items started, %d finished", running.Load(), done.Load())
	}
}

func TestCatch(t *testing.T) {
	const h = "script \"boom\" { do { FAIL(\"a\", \"went wrong\", fix: \"do b\") } }\n"
	runRows(t, h, []row{
		{`boom().catch("a", "caught")`, `"caught"`},
		{`boom().catch("caught")`, `"caught"`},
		{`boom().catch(null)`, `null`},
		{`boom().catch("z", "caught")`, `!a`},
		{`boom().catch("a", [_.code, _.message, _.fix, _.retryable])`, `["a","went wrong","do b",false]`},
		{`then(boom()).catch(_.code)`, `"a"`},
		{`[1].map(boom()).catch(_.code)`, `"a"`},
		{`boom().catch("a", FAIL("second", "m"))`, `!second`},
		{`range(1000000000).then(1).catch(2)`, `!loop_limit`},
		{`then(range(1000000000)).catch(2)`, `!loop_limit`},
	})
}

func TestOwnTimeoutIsUncatchable(t *testing.T) {
	src := `action "slow" { description = "d", output = any, timeout = 1ms, do { then(range(400000).map(_ + 1)).catch("caught") } }
action "outer" { description = "d", output = any, do { slow().catch(_.code) } }`
	rt := newRT(t, src, nil)
	if got := call(t, rt, "slow", ""); got != "!timeout" {
		t.Errorf("own timeout must not be catchable: %s", got)
	}
	if got := call(t, rt, "outer", ""); got != `"timeout"` {
		t.Errorf("a nested action's timeout must be catchable: %s", got)
	}
}

func TestInputOutput(t *testing.T) {
	src := `type P = "low" | "high"
action "a" {
  description = "d"
  input { name: str "n", times: int = 2 "t", tag: str? "g", p: P = "low" "p", wait: duration = 3s "w" }
  output = any
  do { input }
}
action "bad_out" { description = "d", output = int, do { "x" } }
script "s" { input { n: int }, do { then(input.n + 1) } }
action "calls" { description = "d", output = any, do { [a(name: "b", times: 3), s(n: 1)] } }`
	rt := newRT(t, src, nil)
	for args, want := range map[string]string{
		`{"name":"a"}`:                       `{"name":"a","times":2,"p":"low","wait":"3s"}`,
		`{"name":"a","tag":null,"p":"high"}`: `{"name":"a","times":2,"tag":null,"p":"high","wait":"3s"}`,
		`{}`:                                 `!validation_error`,
		`{"name":5}`:                         `!validation_error`,
		`{"name":"a","p":"mid"}`:             `!validation_error`,
		`{"name":"a","nope":1}`:              `!unknown_name`,
	} {
		if got := call(t, rt, "a", args); got != want {
			t.Errorf("%s: got %s want %s", args, got, want)
		}
	}
	if got := call(t, rt, "calls", ""); got != `[{"name":"b","times":3,"p":"low","wait":"3s"},2]` {
		t.Errorf("calls: %s", got)
	}
	if got := call(t, rt, "bad_out", ""); got != "!validation_error" {
		t.Errorf("bad output: %s", got)
	}
	if got := call(t, rt, "nosuch", ""); got != "!unknown_name" {
		t.Errorf("unknown action: %s", got)
	}
}

func TestProjection(t *testing.T) {
	src := `type Item = {id: str, sub: {k: int}}
action "p" { description = "d", output { items: list<Item> "i" }, do { then({items: [{id: "1", sub: {k: 1, x: 2}, x: 3}], x: 4}) } }
action "q" { description = "d", output = any, do { then({x: 4}) } }`
	rt := newRT(t, src, nil)
	if got := call(t, rt, "p", ""); got != `{"items":[{"id":"1","sub":{"k":1}}]}` {
		t.Errorf("projection: %s", got)
	}
	if got := call(t, rt, "q", ""); got != `{"x":4}` {
		t.Errorf("any: %s", got)
	}
}

func TestNullFromAPI(t *testing.T) {
	rt := newRT(t, `action "a" { description = "d", output { id: str "x" }, do { "\{\"id\": null}".json() } }`, nil)
	_, err := rt.Call(context.Background(), "a", nil)
	if err == nil || err.Code != "validation_error" || !strings.Contains(err.Message, "$.id") {
		t.Fatalf("got %+v", err)
	}
}

func TestLimits(t *testing.T) {
	start := time.Now()
	runRows(t, "", []row{
		{`range(1000000000)`, `!loop_limit`},
		{`range(1000000000).map(_)`, `!loop_limit`},
		{`range(600000).map(_)`, `!loop_limit`},
		{`t()`, `!loop_limit`},
		{`range(2).map(t())`, `!loop_limit`},
		{`range(900000).as(a).then(t())`, `!loop_limit`},
		{`"xxxxxxxxxx".then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).len()`, `!loop_limit`},
		{`[1, 2].then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).then(_ + _).len()`, `!loop_limit`},
	})
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("took %v", d)
	}
}

// Each name is recorded once, or 1000 nested calls would copy 1000 growing name lists.
func TestDeepRecursionMemory(t *testing.T) {
	rt := newRT(t, one(`t()`), nil)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := call(t, rt, "t", "")
	runtime.ReadMemStats(&after)
	n := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated %d bytes", n)
	if got != "!loop_limit" || n > 6_000_000 {
		t.Errorf("got %s after allocating %d bytes", got, n)
	}
}

// Recursion through a second action shares the budget too: three lists of 400000 are over the limit.
func TestMutualRecursionSharesBudget(t *testing.T) {
	rt := newRT(t, `action "a" { description = "d", input { n: int "n" }, output = any, do { b(n: input.n) } }
action "b" { description = "d", input { n: int "n" }, output = any, do { range(400000).len().when(input.n > 0, a(n: input.n - 1)) } }`, nil)
	for n, want := range map[string]string{`{"n":1}`: `400000`, `{"n":2}`: `!loop_limit`} {
		if got := call(t, rt, "a", n); got != want {
			t.Errorf("%s: got %s want %s", n, got, want)
		}
	}
}

func TestCodeMode(t *testing.T) {
	src := `secret KEY
setting SKU = "s"
action "double" { description = "d", input { n: int "n" }, output = int, do { then(input.n * 2) } }
script "hidden" { do { 1 } }`
	rt := newRT(t, src, fakeHost{env: map[string]string{"KEY": "s3cr3t"}})
	for code, want := range map[string]string{
		`range(3).map(double(n: _)).sum()`: `6`,
		`[_, input]`:                       `[{},{}]`,
		`hidden()`:                         `!permission_denied`,
		`NOW()`:                            `!permission_denied`,
		`LOG("x")`:                         `!permission_denied`,
		`[1].map(FAIL("a", "b"))`:          `!permission_denied`,
		`GET("https://example.com/")`:      `!permission_denied`,
		`then(KEY)`:                        `!unknown_name`,
		`then(SKU)`:                        `!unknown_name`,
		`then(1 + true)`:                   `!type_error`,
	} {
		c, perr := parser.ParseChain("run_script", []byte(code))
		if perr != nil {
			t.Fatal(perr)
		}
		v, err := rt.RunCodeMode(context.Background(), c)
		if got := result(t, v, err); got != want {
			t.Errorf("%s: got %s want %s", code, got, want)
		}
	}
}

func TestSecretsSettingsAndScrub(t *testing.T) {
	src := `secret KEY
setting N = 3
setting RATE = 1.5
setting ON = false
setting WAIT = 2s
setting NAME
`
	env := map[string]string{"KEY": "s3cr3t-value", "N": "7", "ON": "true", "NAME": "bo"}
	p := src + one(`then([N, RATE, ON, WAIT, NAME])`) +
		`action "leak" { description = "d", output = any, do { then(KEY) } }
action "echo" { description = "d", output = any, do { FAIL("oops", "key is s3cr3t-value here") } }
action "caught" { description = "d", output = any, do { echo().catch(_.message) } }`
	rt := newRT(t, p, fakeHost{env: env})
	if got := call(t, rt, "t", ""); got != `[7,1.5,true,"2s","bo"]` {
		t.Errorf("settings: %s", got)
	}
	if got := call(t, rt, "leak", ""); got != "!secret_leak" {
		t.Errorf("a secret must never be a value: %s", got)
	}
	if _, err := rt.Call(context.Background(), "echo", nil); err == nil || strings.Contains(err.Message, "s3cr3t") {
		t.Errorf("echo: %v", err)
	}
	if got := call(t, rt, "caught", ""); got != `"key is *** here"` {
		t.Errorf("caught: %s", got)
	}
	if err := rt.CheckSettings(); err != nil {
		t.Errorf("settings: %v", err)
	}
	rt = newRT(t, p, fakeHost{env: map[string]string{"N": "many", "NAME": "x"}})
	if err := rt.CheckSettings(); err == nil || err.Code != "validation_error" || !strings.Contains(err.Message, "N") {
		t.Errorf("bad value: %v", err)
	}
	rt = newRT(t, p, fakeHost{})
	if err := rt.CheckSettings(); err == nil || err.Code != "missing_setting" || !strings.Contains(err.Message, "NAME") {
		t.Errorf("missing: %v", err)
	}
	if got := call(t, rt, "t", ""); got != "!missing_setting" {
		t.Errorf("use: %s", got)
	}
}

func TestEvalTestExpression(t *testing.T) {
	rt := newRT(t, one(`then({a: 1})`), nil)
	c, perr := parser.ParseChain("t", []byte(`t().get("a")`))
	if perr != nil {
		t.Fatal(perr)
	}
	v, err := rt.Eval(context.Background(), c)
	if got := result(t, v, err); got != "1" {
		t.Fatalf("got %s", got)
	}
}

func TestUnbuiltEffect(t *testing.T) {
	runRows(t, "", []row{{`ASK("https://x.com", "hi")`, `!internal_error`}})
}

func TestPanicBecomesInternalError(t *testing.T) {
	stub(t, "NOW", func(*frame, *ast.Step) (any, *errs.Error) { panic("kaboom") })
	for _, chain := range []string{`NOW()`, `range(3).map(NOW())`} {
		if got := call(t, newRT(t, one(chain), nil), "t", ""); got != "!internal_error" {
			t.Errorf("%s: %s", chain, got)
		}
	}
}

// Ported from v1: values that repeat themselves stay fast, and cannot blow up as text.
func TestSharedValues(t *testing.T) {
	double := strings.Repeat(".then([_, _])", 40)
	start := time.Now()
	runRows(t, "script \"hold\" { input { x: any }, do { 1 } }\n", []row{
		{`[1]` + double + `.as(a).then(hold(x: a))`, `1`},
		{`[1]` + double + `.as(a).then(a == a)`, `true`},
		{`[1]` + double + `.as(a).then([1]` + double + `).as(b).then([a == b, [a, 1] == [b, 2]])`, `[true,false]`},
		{`[1]` + double + `.text()`, `!too_large`},
		{`[1]` + double + `.as(a).then("x {a}")`, `"x \u003cvalue larger than 10 MB\u003e"`},
		{`[1]` + double + `.as(a).then([a, a].unique().len())`, `!too_large`},
	})
	// generous: -race slows the 10 MB writes about ten times; the bug this guards was a multi-minute hang
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestDepthCaps(t *testing.T) {
	deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
	runRows(t, "", []row{{`"` + deep + `".json()`, `!validation_error`}})
}

// Ported from v1: longest first, and the escaped spellings too.
func TestScrubEscapedAndOrdered(t *testing.T) {
	for i := 0; i < 40; i++ {
		rt := &Runtime{Secrets: map[string]string{"A": "abc", "B": "abcdef", "C": `p"w<x`}}
		out := rt.ScrubText(`x abcdef y {"k":"p\"w\u003cx"} "p\"w<x" p"w<x`)
		for _, bad := range []string{"abc", "def", `p"w<x`, `p\"w<x`, `p\"w\u003cx`} {
			if strings.Contains(out, bad) {
				t.Fatalf("round %d: leaks %q: %s", i, bad, out)
			}
		}
	}
}

func TestAddScrubSkipsDuplicates(t *testing.T) {
	rt := &Runtime{Secrets: map[string]string{}}
	rt.addScrub("abc")
	rt.addScrub("abc")
	rt.addScrub("xyz")
	if len(rt.extra) != 2 || rt.ScrubText("abc xyz") != "*** ***" {
		t.Fatalf("extra = %v", rt.extra)
	}
}

// Ported from v1: parallel items share records.
func TestObjectConcurrentAccess(t *testing.T) {
	o := value.NewObject()
	done := make(chan bool)
	for g := 0; g < 8; g++ {
		go func() {
			for i := 0; i < 500; i++ {
				o.Set(fmt.Sprint(i), i)
				o.Get("1")
				value.Marshal(o)
			}
			done <- true
		}()
	}
	for g := 0; g < 8; g++ {
		<-done
	}
}
