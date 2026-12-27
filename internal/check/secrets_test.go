package check

import "testing"

const secretHdr = `secret KEY
secret PASS
setting USER = "u"
script "f" { input { a: str = "" }, do { input.a } }
`

func secretAct(chain string) string {
	return secretHdr + `action "a" { description = "d", output = any, do { ` + chain + ` } }` + "\n"
}

func TestSecretLeakSuite(t *testing.T) {
	leaks := map[string]string{
		"interpolation":      secretAct(`"k={KEY}"`),
		"interpolated step":  secretAct(`"{KEY.upper()}"`),
		"url":                secretAct(`GET("https://x.com/{KEY}")`),
		"head":               secretAct(`KEY`),
		"head of a step":     secretAct(`KEY.upper()`),
		"record":             secretAct(`{k: KEY}`),
		"list":               secretAct(`[KEY]`),
		"argument":           secretAct(`f(a: KEY)`),
		"query":              secretAct(`GET("https://x.com/").query({k: KEY})`),
		"body":               secretAct(`POST("https://x.com/", {k: KEY})`),
		"log":                secretAct(`LOG(KEY)`),
		"llm":                secretAct(`LLM(KEY)`),
		"compare":            secretAct(`then(KEY == "x")`),
		"plus":               secretAct(`then("a" + KEY)`),
		"as":                 secretAct(`KEY.as(k).then(k)`),
		"then":               secretAct(`then(KEY)`),
		"save":               secretAct(`KEY.SAVE("k")`),
		"fail message":       secretAct(`FAIL("c", "m", fix: KEY)`),
		"run args":           secretAct(`RUN("git", [KEY])`),
		"run stdin":          secretAct(`RUN("git").stdin(KEY)`),
		"env not inline":     secretAct(`RUN("git").env(KEY)`),
		"env interpolated":   secretAct(`RUN("git").env({K: "a{KEY}"})`),
		"header name":        secretAct(`GET("https://x.com/").header(KEY, "v")`),
		"header built":       secretAct(`GET("https://x.com/").header("X", "t {KEY}")`),
		"header computed":    secretAct(`GET("https://x.com/").header("X", KEY.upper())`),
		"basic outside":      secretAct(`GET("https://x.com/").header("X", basic(KEY, PASS))`),
		"catch value":        secretAct(`LLM("x").catch(KEY)`),
		"when block cond":    secretAct(`1.when { KEY == "x" => 1 }`),
		"when block val":     secretAct(`1.when { _ == 1 => KEY }`),
		"when block else":    secretAct(`1.when { _ == 1 => "a", else => KEY }`),
		"paren secret field": secretAct(`(KEY).x`),
		"let secret":         secretAct("let k = KEY\nk"),
		"interp expr secret": secretAct(`"{KEY + KEY}"`),
		"api header":         secretHdr + `api "x" { base = "https://x.com", headers = {a: KEY} }`,
		"api header text":    secretHdr + `api "x" { base = "https://x.com", headers = {a: "t {KEY}"} }`,
		"test line":          secretHdr + `test "t" { expect f() == KEY }`,
	}
	for name, src := range leaks {
		t.Run(name, func(t *testing.T) {
			es := hard(checkSrc(t, src))
			e := find(es, "secret_leak")
			if e == nil {
				t.Fatalf("no secret_leak in %v", es)
			}
			if e.Fix == "" || e.Where == "" {
				t.Errorf("empty fix or where: %+v", e)
			}
		})
	}
	allowed := map[string]string{
		"auth":          secretAct(`GET("https://x.com/").auth(KEY)`),
		"basic":         secretAct(`GET("https://x.com/").auth(basic(USER, PASS))`),
		"basic secrets": secretAct(`GET("https://x.com/").auth(basic(KEY, PASS))`),
		"basic literal": secretAct(`GET("https://x.com/").auth(basic("me", PASS))`),
		"header":        secretAct(`GET("https://x.com/").header("X-Api-Key", KEY)`),
		"run env":       secretAct(`RUN("python", ["a"]).env({K: KEY})`),
		"ask auth":      secretAct(`ASK("https://x.com", "m").auth(KEY)`),
		"api auth":      secretHdr + `api "x" { base = "https://x.com", auth = KEY }`,
		"api basic":     secretHdr + `api "x" { base = "https://x.com", auth = basic(USER, PASS) }`,
		"mcp auth":      secretHdr + `mcp "m" { http = "https://x.com/mcp", auth = KEY }`,
		"raw literal":   secretAct(`r"{KEY}"`),
		"raw triple":    secretAct(`r"""{KEY}"""`),
	}
	for name, src := range allowed {
		t.Run("ok "+name, func(t *testing.T) {
			if es := hard(checkSrc(t, src)); len(es) != 0 {
				t.Fatalf("want none, got %v", es)
			}
		})
	}
}

func TestSecretReportedOnce(t *testing.T) {
	es := hard(checkSrc(t, secretAct(`KEY.upper().trim()`)))
	if len(es) != 1 || es[0].Code != "secret_leak" {
		t.Fatalf("want exactly one secret_leak, got %v", es)
	}
}
