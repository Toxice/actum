package check

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/program"
	"os"
	"path/filepath"
)

// An argument that can only fail at run time is a check error (L6). What is not known is left to the run.
func TestWrongArgumentsAreErrors(t *testing.T) {
	const u = `GET("https://api.x.com/")`
	for _, chain := range []string{
		u + `.timeout(30)`, u + `.timeout(0s)`, u + `.retry(-1)`, u + `.retry("2")`, u + `.query("a=1")`,
		u + `.header(1s, "x")`, u + `.header("X", [1])`,
		`POST("https://api.x.com/", 42)`, `POST(gh, "/x", true)`, `RUN("git", "status")`,
		`WRITE("./out.txt", {a: 1})`, `input.n.then(LLM("x").max_tokens(0))`, `LLM("x").model(3)`, `LLM({a: 1})`,
		`input.xs.map(GET("https://api.x.com/")).limit(0)`, `input.xs.take(-1)`, `input.xs.take("2")`, `range("5")`,
		`input.xs.join(1)`, `KV(5, 1)`, `SAVE(5)`, `RUN("git", []).cwd(1)`, `RUN("git", []).env("A=1")`,
		`TOOL("files/read", "x")`,
		`GET(gh, "repos/a")`, `GET(gh, "//evil.com/x")`, `GET(gh, "/x?u=http://y")`, `GET(gh, "repos/{input.n}")`,
	} {
		es := hard(checkSrc(t, "mcp \"files\" { stdio = \"x\" }\n"+act(chain)))
		if len(es) != 1 || es[0].Fix == "" {
			t.Errorf("%s: %v", chain, es)
		}
	}
	for _, chain := range []string{
		u + `.timeout(30s).retry(0)`, u + `.query({a: 1})`, u + `.header("X", 5)`, `POST("https://api.x.com/", "text")`,
		`POST("https://api.x.com/", input.xs)`, `POST("https://api.x.com/", null)`, `GET(gh, "/repos/{input.n}")`,
		`input.xs.first().then(WRITE("./out.txt", _))`, `input.xs.first().then(POST("https://api.x.com/", _))`,
		`input.xs.take(input.n)`, `input.xs.contains(1)`, `GET("https://api.x.com/").then(RUN("git", _))`,
	} {
		if es := hard(checkSrc(t, act(chain))); len(es) != 0 {
			t.Errorf("%s: %v", chain, es)
		}
	}
}

func TestLiteralsOfBlocksAreChecked(t *testing.T) {
	bad := map[string]string{
		"api without a scheme":  `api "b" { base = "api.github.com" }`,
		"api with another one":  `api "b" { base = "ftp://x.com" }`,
		"int default is text":   "script \"s\" {\n input { n: int = \"10\" }\n do { input.n }\n}",
		"enum default":          "script \"s\" {\n input { p: \"low\" | \"high\" = \"medium\" }\n do { input.p }\n}",
		"null default":          "script \"s\" {\n input { n: int = null }\n do { input.n }\n}",
		"FAIL code upper":       "script \"s\" { do { FAIL(\"EMPTY_ID\", \"m\") } }",
		"FAIL code with dashes": "script \"s\" { do { FAIL(\"empty-id\", \"m\") } }",
		"plain gRPC elsewhere":  "script \"s\" { do { GRPC(\"grpc://pay.internal:443/p.S/M\", {}) } }",
	}
	for name, src := range bad {
		if es := hard(checkSrc(t, block(src))); len(es) != 1 || es[0].Fix == "" {
			t.Errorf("%s: %v", name, es)
		}
	}
	for name, src := range map[string]string{
		"good defaults": "script \"s\" {\n input { n: int = 3, f: float = 1, s: str? = null, l: list<\"a\"> = [\"a\"] }\n do { input.n }\n}",
		"loopback":      "script \"s\" { do { GRPC(\"grpc://127.0.0.1:443/p.S/M\", {}) } }",
		"named host":    "script \"s\" {\n allow { net = [\"pay.internal\"] }\n do { GRPC(\"grpc://pay.internal:443/p.S/M\", {}) }\n}",
	} {
		if es := hard(checkSrc(t, block(src))); len(es) != 0 {
			t.Errorf("%s: %v", name, es)
		}
	}
}

// A type name for T? is optional everywhere T? is (L8).
func TestOptionalAliasIsOptional(t *testing.T) {
	src := "type MaybeStr = str?\nscript \"greet\" {\n input { name: MaybeStr }\n do { input.name.or(\"world\") }\n}\nscript \"s\" { do { greet() } }"
	if es := hard(checkSrc(t, block(src))); len(es) != 0 {
		t.Errorf("%v", es)
	}
}

// A few lines of types must not expand without bound (L3).
func TestTypeExpansionHasABudget(t *testing.T) {
	var src strings.Builder
	src.WriteString("type A0 = {a: str, b: str}\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&src, "type A%d = {a: A%d, b: A%d}\n", i, i-1, i-1)
	}
	src.WriteString("action \"x\" {\n description = \"d\"\n input { v: A60 \"v\" }\n output = A60\n do { input.v }\n}\n")
	path := filepath.Join(t.TempDir(), "x.act")
	os.WriteFile(path, []byte(src.String()), 0o644)
	start := time.Now()
	p, es := program.Load(path)
	if len(es) == 0 || !strings.Contains(es[0].Message, "2000") || es[0].Fix == "" {
		t.Fatalf("errors: %v", es)
	}
	Check(p)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}
