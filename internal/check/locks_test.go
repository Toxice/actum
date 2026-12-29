package check

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/program"
)

func TestLockWarnings(t *testing.T) {
	const top = `script "fetch" { input { u: str }, do { GET("https://x.com/a") } }
`
	for _, c := range []struct {
		chain string
		want  string // the warning code, or ""
	}{
		{`KV("a").then(GET("https://x.com/a")).SAVE("a")`, "lock_held_across_effect"},
		{`KV("a").when { _ == null => GET("https://x.com/a"), else => _ }.SAVE("a")`, "lock_held_across_effect"},
		{"let old = KV(\"a\", [])\nlet x = GET(\"https://x.com/a\")\nold.append(x).SAVE(\"a\")", "lock_held_across_effect"},
		{"let x = GET(\"https://x.com/a\")\nlet old = KV(\"a\", [])\nold.append(x).SAVE(\"a\")", ""},
		{`KV("a").then(fetch(u: "x")).SAVE("a")`, "lock_held_across_effect"}, // the callee does the I/O
		{`range(2).map(KV("a").then(LLM("x")).SAVE("a"))`, "lock_held_across_effect"},
		{`KV("a").then({at: NOW(), id: UUID()}).tap(LOG("x")).SAVE("a")`, ""},
		{`GET("https://x.com/a").then(KV("a")).SAVE("a").then(GET("https://x.com/b"))`, ""},
		{`KV("a", GET("https://x.com/a")).SAVE("a")`, ""}, // the default is fetched before the lock
		{`KV("a").then(GET("https://x.com/a"))`, ""},      // never saved, so never locked
		{`KV("a:{input.x}").as(a).then(KV("b:{input.x}")).SAVE("b:{input.x}").then(a).SAVE("a:{input.x}")`, "dynamic_key_lock"},
		{`KV("a:{input.x}").SAVE("a:{input.x}").then(KV("b:{input.x}")).SAVE("b:{input.x}")`, ""},
		{`KV("a").as(a).then(KV("b")).SAVE("b").then(a).SAVE("a")`, ""}, // two literal keys
	} {
		es := checkSrc(t, top+`script "t" { input { x: str }, do { `+c.chain+` } }`)
		if len(hard(es)) > 0 {
			t.Errorf("%s: %v", c.chain, hard(es))
			continue
		}
		got := ""
		for _, code := range []string{"lock_held_across_effect", "dynamic_key_lock"} {
			if e := find(es, code); e != nil {
				got += code
				if !e.Warning || e.Fix == "" {
					t.Errorf("%s: %+v must be a warning with a fix", c.chain, e)
				}
			}
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.chain, got, c.want)
		}
	}
}

func TestAppendixHasNoLockWarnings(t *testing.T) {
	files, _ := filepath.Glob("../parser/testdata/appendix/*.act")
	for _, f := range files {
		es := checkFile(t, f)
		for _, code := range []string{"lock_held_across_effect", "dynamic_key_lock"} {
			if e := find(es, code); e != nil {
				t.Errorf("%s: %v", f, e)
			}
		}
	}
}

func TestLockReleasedEarly(t *testing.T) {
	const top = `script "load" { input { x: str? }, do { KV("a", []) } }
script "load_deep" { do { load() } }
script "store" { input { v: any }, do { input.v.SAVE("a") } }
script "add" { input { v: int }, do { KV("a", []).append(input.v).SAVE("a") } }
`
	for _, c := range []struct {
		chain string
		warn  bool
	}{
		{`load().append(1).SAVE("a")`, true},
		{`load_deep().append(1).SAVE("a")`, true},
		{`[1].map(KV("a", [])).SAVE("a")`, true},
		{`[1].map(load()).SAVE("a")`, true},
		{`load().then(store(v: _))`, true}, // the save is in another callee
		{`load().then([1].map(SAVE("a")))`, true},
		{`[1].map(KV("a", []).append(_).then(_).SAVE("b")).SAVE("a")`, true},

		{`KV("a", []).append(1).SAVE("a")`, false},
		{`add(v: 1)`, false},
		{`add(v: 1).then(add(v: 2))`, false},
		{`[1, 2].map(KV("a", []).append(_).SAVE("a"))`, false},
		{`[1, 2].map(add(v: _))`, false},
		{`KV("a", []).as(old).then(load()).SAVE("a")`, false},       // the caller holds the lock itself
		{`KV("a", []).then([1].map(KV("a", []))).SAVE("a")`, false}, // the item shares the caller's lock
		{`load().then(KV("a", [])).append(1).SAVE("a")`, false},     // read again, under the lock
		{`load().SAVE("b")`, false},                                 // another key
		{`load()`, false},
		{`[1].SAVE("a").then(load())`, false},
		{`load(x: "k").SAVE("a:{input.x}")`, false}, // not a literal key
	} {
		es := checkSrc(t, top+`script "t" { input { x: str }, do { `+c.chain+` } }`)
		if len(hard(es)) > 0 {
			t.Errorf("%s: %v", c.chain, hard(es))
			continue
		}
		e := find(es, "lock_released_early")
		if (e != nil) != c.warn {
			t.Errorf("%s: %v, want warning = %v", c.chain, e, c.warn)
		} else if e != nil && (!e.Warning || !strings.Contains(e.Fix, "one chain")) {
			t.Errorf("%s: %+v must be a warning that says to use one chain", c.chain, e)
		}
	}
}

func TestShippedProgramsHaveNoEarlyRelease(t *testing.T) {
	var files []string
	for _, g := range []string{"../parser/testdata/appendix/*.act", "../../examples/*.act", "../../evals/expected/*.act", "../../evals/out/*.act", "../../evals/out/*/*.act"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	for _, f := range files {
		p, errList := program.Load(f)
		if len(errList) > 0 {
			continue
		}
		if e := find(Check(p), "lock_released_early"); e != nil {
			t.Errorf("%s: %v", f, e)
		}
	}
}
