package check

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/program"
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
		{`do { ASK(input.x, "hi") }`, "net"},
		{`do { GRPC(input.x, {}) }`, "net"},
		{`do { TOOL(input.x, {}) }`, "mcp"},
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
