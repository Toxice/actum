package check

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/program"
)

// A target built at run time gives no permission, so with none of that kind the step can never succeed.
func TestBuiltTargetWithoutAnyPermission(t *testing.T) {
	const top = `mcp "files" { stdio = "files-server" }
api "gh" { base = "https://api.github.com" }
`
	for _, c := range []struct {
		body string
		want string // the allow key the fix must name, or ""
	}{
		{`do { READ(input.x) }`, "read"},
		{`do { "a".then(READ(_)) }`, "read"},
		{`do { READ("{input.x}") }`, "read"},
		{`do { WRITE(input.x, "t") }`, "write"},
		{`do { RUN(input.x) }`, "run"},
		{`do { GET(input.x) }`, "net"},
		{`do { POST("https://api.x.com{input.x}") }`, "net"},
		{`do { ASK(input.x, "hi") }`, "peer"},
		{`do { ASK("dana/{input.x}", "hi") }`, ""},
		{`allow { peer = ["dana"] }, do { ASK(input.x, "hi") }`, ""},
		{`do { GRPC(input.x, {}) }`, "net"},
		{`do { TOOL(input.x, {}) }`, "mcp"},
		{`do { input.x.when { _ != "" => READ(input.x), else => "" } }`, "read"},
		{`do { (input.x + ".txt").then(READ(_)) }`, "read"},
		{`do { input.x.when { _ != "" => GET("https://a.com/x"), else => "" }.then(GET(_.url)) }`, ""},
		// a write permission does not allow a write elsewhere to be checked here, but no write means none
		{`do { READ("./d/a").then(WRITE(input.x, _)) }`, "write"},

		{`allow { read = ["./d"] }, do { READ(input.x) }`, ""},
		{`allow { write = ["./d"] }, do { READ(input.x) }`, ""},
		{`allow { net = ["a.com"] }, do { GET(input.x) }`, ""},
		{`do { READ("./d/a").then(READ(input.x)) }`, ""},
		{`do { GET("https://a.com/x").then(GET(_.url)) }`, ""},
		{`do { RUN("go").then(RUN(_)) }`, ""},
		{`do { READ("./d/{input.x}") }`, ""},
		{`do { GET(gh, "/repos/{input.x}") }`, ""},
		{`do { TOOL("files/{input.x}", {}) }`, ""},
	} {
		es := checkSrc(t, top+`script "t" { input { x: str }, `+c.body+` }`)
		e := find(es, "permission_denied")
		switch {
		case c.want == "":
			if e != nil {
				t.Errorf("%s: %v", c.body, e)
			}
		case e == nil || e.Warning || !strings.Contains(e.Fix, "allow { "+c.want+" = [") || e.Where == "":
			t.Errorf("%s: got %v, want an error whose fix adds allow %s", c.body, es, c.want)
		}
	}
}

func TestShippedProgramsCanReachTheirTargets(t *testing.T) {
	var files []string
	for _, g := range []string{"../parser/testdata/appendix/*.act", "../../examples/*.act", "../../evals/expected/*.act"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	for _, f := range files {
		p, errList := program.Load(f)
		if len(errList) > 0 {
			continue
		}
		if e := find(Check(p), "permission_denied"); e != nil {
			t.Errorf("%s: %v", f, e)
		}
	}
	p, _ := program.Load("../../evals/out/v2-run2/2.act")
	if find(Check(p), "permission_denied") == nil {
		t.Error("evals/out/v2-run2/2.act reads input.path with no allow and must fail check")
	}
}

// A url built at run time has a way to the block's host: the fix names it, and every way it offers passes.
func TestBuiltPathFixNamesTheBlock(t *testing.T) {
	const gh = `api "gh" { base = "https://api.github.com" }` + "\n"
	const two = gh + `api "b" { base = "https://b.example" }` + "\n"
	script := func(apis, chain string) string {
		return apis + `script "t" { input { p: str, path: str }, do { ` + chain + ` } }`
	}
	for _, c := range []struct {
		apis, chain string
		want, not   []string
	}{
		{gh, `GET("/x/" + input.p)`, []string{`GET("/items/{input.id}")`, `GET(gh, ...)`}, []string{"allow"}},
		{gh, `POST("/x/" + input.p + "/y", {})`, []string{`POST("/items/{input.id}", ...)`, `POST(gh, ...)`}, []string{"allow"}},
		{two, `GET("/x/" + input.p)`, []string{`GET(b, ...)`}, []string{"allow", `"/items`}},
		{"", `GET("/x/" + input.p)`, []string{"add an api block", `GET("/items/{input.id}")`}, []string{"allow"}},
		{gh, `GET(input.path)`, []string{`GET(gh, ...)`, "full URL", "allow { net = ["}, []string{`"/items`}},
	} {
		es := hard(checkSrc(t, script(c.apis, c.chain)))
		if len(es) != 1 {
			t.Errorf("%s: %v", c.chain, es)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(es[0].Fix, w) {
				t.Errorf("%s: fix %q lacks %q", c.chain, es[0].Fix, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(es[0].Fix, n) {
				t.Errorf("%s: fix %q offers %q", c.chain, es[0].Fix, n)
			}
		}
	}
	for _, src := range []string{
		script(gh, `GET("/items/{input.p}")`), script(gh, `GET(gh, "/x/" + input.p)`), script(gh, `GET(gh, input.path)`),
	} {
		if es := hard(checkSrc(t, src)); len(es) != 0 {
			t.Errorf("%s: %v", src, es)
		}
	}
}
