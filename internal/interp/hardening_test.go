package interp

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/value"
)

func TestParWritesOneRecord(t *testing.T) {
	var items []string
	for i := 0; i < 300; i++ {
		items = append(items, fmt.Sprint(i))
	}
	src := "action t() -> int \"d\" {\n let acc = {}\n par([" + strings.Join(items, ",") + "], (x) => { acc[\"k{x}\"] = x })\n return acc.keys().len()\n}\n"
	for round := 0; round < 5; round++ {
		if got, err := call(t, src, "t", nil); err != nil || got != "300" {
			t.Fatalf("par writes: %s %v", got, err)
		}
	}
}

func TestEnvRefusesSecrets(t *testing.T) {
	src := "secret NOTION_KEY\naction a() -> any \"d\" { return env(\"NOTION_KEY\") }\naction b() -> any \"d\" { return env(\"ANTHROPIC_API_KEY\") }\naction c() -> any \"d\" { return env(\"ACTUM_SURELY_UNSET_VAR\", 1) }\n"
	for _, n := range []string{"a", "b"} {
		if _, err := call(t, src, n, nil); err == nil || err.Code != "secret_leak" || !strings.Contains(err.Fix, "directly") {
			t.Errorf("%s: %v", n, err)
		}
	}
	if got, err := call(t, src, "c", nil); err != nil || got != "1" {
		t.Errorf("c: %s %v", got, err)
	}
}

func TestCatchRules(t *testing.T) {
	src := `
action own() -> any "d" timeout 50ms { try { while true { let x = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((y) => y * 2) } } catch e { return "caught " + e.code } }
action loops() -> any "d" { try { while true { } } catch e { return "caught " + e.code } }
action inner() -> int "d" timeout 20ms { while true { let x = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10].map((y) => y * 2) } }
action nested() -> any "d" { try { return inner() } catch e { return "caught " + e.code } }
`
	for name, want := range map[string]string{"own": "timeout", "loops": "loop_limit"} {
		if _, err := call(t, src, name, nil); err == nil || err.Code != want {
			t.Errorf("%s must not be catchable: %v", name, err)
		}
	}
	if got, err := call(t, src, "nested", nil); err != nil || got != `"caught timeout"` {
		t.Errorf("nested: %s %v", got, err)
	}
}

func TestScrubEscapedAndOrdered(t *testing.T) {
	p := load(t, "action lg() -> null \"d\" { log(\"x abcdef y\", {k: \"p\\\"w<x\"}) }\naction ti() -> any \"d\" { return \"a\\\"b\".to_int() }\n")
	for i := 0; i < 40; i++ {
		rt := New(p, nil)
		var buf bytes.Buffer
		rt.Log = &buf
		rt.Secrets = map[string]string{"A": "abc", "B": "abcdef", "C": `p"w<x`}
		if _, err := rt.CallAction(context.Background(), "lg", nil); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		for _, bad := range []string{"abc", `p"w<x`, `p\"w<x`, `p\"w\u003cx`, "def"} {
			if strings.Contains(out, bad) {
				t.Fatalf("round %d: log leaks %q: %s", i, bad, out)
			}
		}
	}
	rt := New(p, nil)
	rt.Secrets = map[string]string{"K": `a"b`}
	_, err := rt.CallAction(context.Background(), "ti", nil)
	if err == nil || strings.Contains(err.Message, `a"b`) || strings.Contains(err.Message, `a\"b`) {
		t.Errorf("to_int error leaks: %v", err)
	}
}

func TestDepthCaps(t *testing.T) {
	if _, err := body(t, "let a = {}\na.me = a\nreturn a.to_json()"); err == nil || err.Code != "type_error" {
		t.Errorf("cycle to_json: %v", err)
	}
	if got, err := body(t, "let a = {}\na.me = a\nlet b = {}\nb.me = b\nreturn a == b"); err != nil || got != "false" {
		t.Errorf("cycle ==: %s %v", got, err)
	}
	deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
	if _, err := body(t, `return json.parse("`+deep+`")`); err == nil || err.Code != "validation_error" {
		t.Errorf("deep json: %v", err)
	}
}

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

func TestAddScrubSkipsDuplicates(t *testing.T) {
	rt := &Runtime{Secrets: map[string]string{}}
	rt.addScrub("abc")
	rt.addScrub("abc")
	rt.addScrub("xyz")
	if len(rt.extra) != 2 || rt.ScrubText("abc xyz") != "*** ***" {
		t.Fatalf("extra = %v", rt.extra)
	}
}

func TestCyclicValueToActionIsAnError(t *testing.T) {
	src := "action take(x: any) -> int \"d\" { return 1 }\naction rec() -> int \"d\" { let a = {w: 1}\n a.me = a\n return take(a) }\naction lst() -> int \"d\" { let l = [1]\n l[0] = l\n return take(l) }\naction shared() -> int \"d\" { let s = {w: 1}\n return take([s, s, {k: s}]) }\n"
	for _, n := range []string{"rec", "lst"} {
		if _, err := call(t, src, n, nil); err == nil || err.Code != "type_error" || !strings.Contains(err.Message, "contains itself") {
			t.Errorf("%s: %v", n, err)
		}
	}
	if got, err := call(t, src, "shared", nil); err != nil || got != "1" {
		t.Errorf("shared (not a cycle): %s %v", got, err)
	}
}

func TestConstantsAreFrozen(t *testing.T) {
	src := `server t "T"
let CONFIG = {n: 1, tags: ["a", "b"], inner: {k: 1}}
let NUMS = [1, 2, 3]
action field() -> any "d" { CONFIG.n = CONFIG.n + 1
 return CONFIG.n }
action key() -> any "d" { CONFIG["n"] = 5
 return CONFIG.n }
action alias() -> any "d" { let c = CONFIG
 c.n = 2
 return c.n }
action nested() -> any "d" { CONFIG.inner.k = 2
 return 1 }
action tag() -> any "d" { CONFIG.tags[0] = "z"
 return 1 }
action tagAlias() -> any "d" { let t = CONFIG.tags
 t[0] = "z"
 return 1 }
action nums() -> any "d" { NUMS[0] = 9
 return 1 }
action copyRec() -> any "d" { let c = CONFIG.merge({})
 c.n = 7
 return [c.n, CONFIG.n] }
action copyList() -> any "d" { let c = NUMS.slice(0)
 c[0] = 9
 return [c, NUMS] }
action read() -> any "d" { return [CONFIG.n, NUMS[0], CONFIG.tags.len()] }
`
	for _, n := range []string{"field", "key", "alias", "nested", "tag", "tagAlias", "nums"} {
		for round := 0; round < 2; round++ { // a second call: nothing changed behind our back
			if _, err := call(t, src, n, nil); err == nil || err.Code != "type_error" || err.Message != "constants cannot be changed" || !strings.Contains(err.Fix, "copy it first") {
				t.Errorf("%s: %v", n, err)
			}
		}
	}
	for n, want := range map[string]string{"copyRec": "[7,1]", "copyList": "[[9,2,3],[1,2,3]]", "read": "[1,1,2]"} {
		if got, err := call(t, src, n, nil); err != nil || got != want {
			t.Errorf("%s: %s %v", n, got, err)
		}
	}
}

func TestSharedValueWalkIsLinear(t *testing.T) {
	src := "action take(x: any) -> int \"d\" { return 1 }\naction t() -> int \"d\" { let a = [1]\n let i = 0\n while i < 30 { a = [a, a]\n i = i + 1 }\n return take(a) }\n"
	start := time.Now()
	if got, err := call(t, src, "t", nil); err != nil || got != "1" {
		t.Fatalf("got %s %v", got, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestEqualityOfSharedValueIsFast(t *testing.T) {
	src := "action t() -> bool \"d\" { let a = json.parse(\"[1]\")\n let i = 0\n while i < 40 { a = [a, a]\n i = i + 1 }\n return a == a }\n"
	start := time.Now()
	if got, err := call(t, src, "t", nil); err != nil || got != "true" || time.Since(start) > time.Second {
		t.Fatalf("got %s %v after %v", got, err, time.Since(start))
	}
}

func TestEqualityOfTwoSharedValuesIsFast(t *testing.T) {
	src := "fn dag() -> any { let a = json.parse(\"[1]\")\n let i = 0\n while i < 40 { a = [a, a]\n i = i + 1 }\n return a }\naction t() -> bool \"d\" { return dag() == dag() }\naction ne() -> bool \"d\" { let x = dag()\n let y = dag()\n return [x, 1] == [y, 2] }\n"
	start := time.Now()
	if got, err := call(t, src, "t", nil); err != nil || got != "true" {
		t.Fatalf("got %s %v", got, err)
	}
	if got, err := call(t, src, "ne", nil); err != nil || got != "false" || time.Since(start) > time.Second {
		t.Fatalf("got %s %v after %v", got, err, time.Since(start))
	}
}

func TestSharedValueAsJSONIsTooLarge(t *testing.T) {
	src := "action t() -> any \"d\" { let a = json.parse(\"[1]\")\n let i = 0\n while i < 30 { a = [a, a]\n i = i + 1 }\n return a.to_json() }\naction s() -> any \"d\" { let a = json.parse(\"[1]\")\n let i = 0\n while i < 30 { a = [a, a]\n i = i + 1 }\n return json.stringify(a) }\n"
	for _, n := range []string{"t", "s"} {
		start := time.Now()
		// generous: -race slows the 10 MB write ~10x; the bug this guards was a multi-minute hang
		if _, err := call(t, src, n, nil); err == nil || err.Code != "too_large" || !strings.Contains(err.Message, "10 MB") || time.Since(start) > 30*time.Second {
			t.Errorf("%s: %v after %v", n, err, time.Since(start))
		}
	}
}

func TestInterpolatingHugeSharedValueIsFast(t *testing.T) {
	src := "action t() -> str \"d\" { let a = json.parse(\"[1]\")\n let i = 0\n while i < 30 { a = [a, a]\n i = i + 1 }\n return \"x {a}\" }\n"
	start := time.Now()
	// generous: -race slows the 10 MB write ~10x; the bug this guards was a multi-minute hang
	if got, err := call(t, src, "t", nil); err != nil || got != `"x \u003cvalue larger than 10 MB\u003e"` || time.Since(start) > 30*time.Second {
		t.Fatalf("got %s %v after %v", got, err, time.Since(start))
	}
}
