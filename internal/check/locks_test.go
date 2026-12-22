package check

import (
	"path/filepath"
	"testing"
)

func TestLockWarnings(t *testing.T) {
	const top = `script "fetch" { input { u: str }, do { GET("https://x.com/a") } }
`
	for _, c := range []struct {
		chain string
		want  string // the warning code, or ""
	}{
		{`KV("a").then(GET("https://x.com/a")).SAVE("a")`, "lock_held_across_effect"},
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
