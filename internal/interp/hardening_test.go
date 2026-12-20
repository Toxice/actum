package interp

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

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
