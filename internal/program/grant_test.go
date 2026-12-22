package program

import (
	"slices"
	"strings"
	"testing"
)

// A "*" in a literal is not a wildcard anyone asked for: only allow writes one.
func TestWildcardHostIsNeverInferred(t *testing.T) {
	for _, body := range []string{
		`GET("https://*.com/")`, `GET("https://*/x")`, `GET(star, "/x")`, `ASK("https://*.com", "m")`,
		`GRPC("grpcs://*.com:443/p.S/M", {})`,
	} {
		p := action(t, body, `api "star" { base = "https://*.com" }`+"\n")
		if got := p.PermissionList(p.Actions["a"]); len(got) != 0 {
			t.Errorf("%s: %v", body, got)
		}
		if set := p.Permissions(p.Actions["a"]); set.Host("evil.com") {
			t.Errorf("%s reaches evil.com", body)
		}
	}
}

// A literal prefix never opens a disk or share, however it climbs there.
func TestClimbingPrefixIsNeverInferred(t *testing.T) {
	up := strings.Repeat("../", 40)
	for _, path := range []string{
		up + "{input.p}", up + "etc/../{input.p}", up, "C:/../{input.p}", `C:\\..\\{input.p}`, "./C:/../{input.p}", "C:../{input.p}", "c:/a/../../x/{input.p}",
	} {
		for _, step := range []string{`READ("` + path + `")`, `WRITE("` + path + `", "x")`} {
			p := action(t, step, "")
			a := p.Actions["a"]
			set := p.Permissions(a)
			if got := p.PermissionList(a); len(got) != 0 || len(set.Read)+len(set.Write)+len(set.ReadFiles)+len(set.WriteFiles) != 0 {
				t.Errorf("%s: %v %v %v", step, got, set.Read, set.Write)
			}
		}
	}
	// one level up is an ordinary folder, shown as written
	p := action(t, `READ("../x/{input.p}")`, "")
	if got := p.PermissionList(p.Actions["a"]); !slices.Equal(got, []string{"read ../x"}) {
		t.Errorf("../x: %v", got)
	}
}

// The list a person reviews holds everything a tool can reach through what it calls.
func TestPermissionListFollowsCalls(t *testing.T) {
	p := action(t, `run_it(cmd: "x")`, `script "run_it" {
  input { cmd: str }
  do { RUN("sh", ["-c", input.cmd]).then(deeper()) }
}
action "deeper" {
  allow { net = ["*.x.com"] }
  do { WRITE("./out.txt", "x").then(run_it(cmd: "y")) }
}
`)
	a := p.Actions["a"]
	want := []string{"net *.x.com", "run sh", "write ./out.txt"}
	if got := p.PermissionList(a); !slices.Equal(got, want) {
		t.Errorf("list = %v, want %v", got, want)
	}
	if sig := p.Signature(a); !strings.Contains(sig, "[run sh]") || !strings.Contains(sig, "[unrestricted]") {
		t.Errorf("signature = %s", sig)
	}
	// running it, each block still has only its own
	if set := p.Permissions(a); len(set.Run) != 0 || len(set.Write) != 0 || len(set.Net) != 0 {
		t.Errorf("a's own permissions grew: %+v", set)
	}
}
