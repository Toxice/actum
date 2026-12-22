package check

import "testing"

func TestSecretLeakSuite(t *testing.T) {
	const allow = "  allow net \"x.com\"\n  allow llm\n  allow store\n  allow run \"python\"\n"
	leaks := map[string]string{
		"interpolation": act(allow, "  let s = \"k={KEY}\"\n  return s"),
		"plus":          act(allow, "  let s = \"a\" + KEY\n  return s"),
		"return":        act(allow, "  return KEY"),
		"log":           act(allow, "  log(KEY)\n  return null"),
		"llm":           act(allow, "  return llm.ask(KEY)"),
		"store set":     act(allow, "  store.set(\"k\", KEY)\n  return null"),
		"store update":  act(allow, "  store.update(\"k\", (o) => o, KEY)\n  return null"),
		"list":          act(allow, "  let l = [KEY]\n  return l"),
		"record":        act(allow, "  let r = {a: KEY}\n  return r"),
		"map as body":   act(allow, "  return http.post(\"https://x.com\", {\"a\": KEY})"),
		"assign any":    act(allow, "  let x = http.get(\"https://x.com\")\n  x = KEY\n  return null"),
		"assign field":  act(allow, "  let m = {a: 1}\n  m.a = KEY\n  return null"),
		"lambda":        act(allow, "  return [1].map((x) => KEY)"),
		"lambda alias":  act(allow, "  let k = KEY\n  return [1].map((x) => k)"),
		"action param":  hdr + "action b(k: secret) -> int\n  \"d\"\n{\n  return 1\n}\n",
		"other arg":     act(allow, "  return time.format(KEY, \"YYYY\")"),
		"method":        act(allow, "  return KEY.upper()"),
		"query":         act(allow, "  return http.get(\"https://x.com\", query: {k: KEY})"),
		"env()":         act(allow, "  return env(\"KEY\")"),
		"alias":         act(allow, "  let k = KEY\n  let s = \"{k}\"\n  return s"),
		"alias chain":   act(allow, "  let k = KEY\n  let j = k\n  return j"),
		"reassign":      act(allow, "  let k = KEY\n  let j = KEY\n  j = k\n  return \"{j}\""),
		"headers var":   act(allow, "  let h = {a: KEY}\n  return http.get(\"https://x.com\", headers: h)"),
		"fn arg":        hdr + "fn f(k: str) -> str {\n  return k\n}\n" + actOnly("", "  return f(KEY)"),
	}
	for name, src := range leaks {
		t.Run(name, func(t *testing.T) {
			e := find(hard(checkSrc(t, src)), "secret_leak")
			if e == nil {
				t.Fatalf("no secret_leak in %v", checkSrc(t, src))
			}
			if e.Fix == "" || e.Where == "" {
				t.Errorf("empty fix or where: %+v", e)
			}
		})
	}
	allowed := map[string]string{
		"auth":          act(allow, "  return http.get(\"https://x.com\", auth: KEY)"),
		"basic":         act(allow, "  return http.get(\"https://x.com\", auth: basic(KEY, KEY))"),
		"headers":       act(allow, "  return http.get(\"https://x.com\", headers: {\"X-Api-Key\": KEY})"),
		"run env":       act(allow, "  return run(\"python\", [\"a\"], env: {K: KEY}).out"),
		"fn secret":     hdr + "fn f(k: secret) -> int {\n  return 1\n}\n" + actOnly("", "  return f(KEY)"),
		"alias to auth": act(allow, "  let k = KEY\n  return http.get(\"https://x.com\", auth: k)"),
		"fn uses param": hdr + "fn f(k: secret) -> any {\n  return http.get(\"https://x.com\", auth: k)\n}\n" + actOnly("", "  return f(KEY)"),
	}
	for name, src := range allowed {
		t.Run("ok "+name, func(t *testing.T) {
			if es := hard(checkSrc(t, src)); len(es) != 0 {
				t.Fatalf("want none, got %v", es)
			}
		})
	}
}

func TestSecretWrappedAndBasic(t *testing.T) {
	const allow = "  allow net \"x.com\"\n"
	leaks := map[string]string{
		"basic logged":     act(allow, "  log(basic(KEY, KEY))\n  return null"),
		"basic let return": act(allow, "  let b = basic(KEY, \"x\")\n  log(b)\n  return null"),
		"basic field":      act(allow, "  let b = basic(KEY, \"x\")\n  return b.user"),
		"optional param":   hdr + "action b(k: secret?) -> int\n  \"d\"\n{\n  return 1\n}\n",
		"list param":       hdr + "action b(k: list<secret>) -> int\n  \"d\"\n{\n  return 1\n}\n",
		"fn optional log":  hdr + "fn f(k: secret?) -> int {\n  log(k)\n  return 1\n}\n" + actOnly("", "  return 1"),
		"fn list log":      hdr + "fn f(k: list<secret>) -> int {\n  log(k)\n  return 1\n}\n" + actOnly("", "  return 1"),
	}
	for name, src := range leaks {
		t.Run(name, func(t *testing.T) {
			if find(hard(checkSrc(t, src)), "secret_leak") == nil {
				t.Fatalf("no secret_leak in %v", checkSrc(t, src))
			}
		})
	}
	for name, src := range map[string]string{
		"basic auth":     act(allow, "  return http.get(\"https://x.com\", auth: basic(KEY, \"x\"))"),
		"secret default": hdr + "fn f(k: secret = KEY) -> int {\n  return 1\n}\n" + actOnly("", "  return f()"),
	} {
		t.Run("ok "+name, func(t *testing.T) {
			if es := hard(checkSrc(t, src)); len(es) != 0 {
				t.Fatalf("want none, got %v", es)
			}
		})
	}
	es := hard(checkSrc(t, act("", "  return KEY.upper()")))
	if len(es) != 1 || es[0].Code != "secret_leak" {
		t.Fatalf("want exactly one secret_leak, got %v", es)
	}
}
