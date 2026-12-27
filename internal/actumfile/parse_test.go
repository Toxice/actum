package actumfile_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/actumfile"
	"github.com/toxice/actum/internal/errs"
)

const specExample = `actumfile 1

// The shape of the payments backend. No keys live here.
project "payments-api" {
  description = "Shared tools and coding sessions for the payments backend"
}

transport {
  mode  = "relay"
  relay = "https://Relay.Example.com/"
}

load {
  files = [
    "./tools/repo.act",
    "./tools/ci.act",
  ]
}

slot "backend"  { description = "Go API and database work" }
slot "frontend" { description = "Web dashboard and checkout UI" }
slot "reviewer" { description = "Code review and test triage" }

# a role per kind of teammate
role "teammate" {
  allow    = ["repo/search", "repo/diff", "ci/status"]
  sessions = ["backend", "frontend", "reviewer"]
  per_hour = 120
}

role "reviewer" {
  allow    = ["repo/search", "ci/status"]
  sessions = ["reviewer"]
}
`

func mustParse(t *testing.T, src string, opt actumfile.Options) *actumfile.File {
	t.Helper()
	f, es := actumfile.Parse("Actumfile", []byte(src), opt)
	if len(es) > 0 || f == nil {
		t.Fatalf("parse: %v", es)
	}
	return f
}

func codes(es []*errs.Error) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Code)
	}
	return out
}

func TestParseSpecExample(t *testing.T) {
	f := mustParse(t, specExample, actumfile.Options{})
	want := &actumfile.File{
		Project:   actumfile.Project{Name: "payments-api", Description: "Shared tools and coding sessions for the payments backend"},
		Transport: actumfile.Transport{Mode: actumfile.ModeRelay, Relay: "https://relay.example.com"},
		Load:      []string{"tools/repo.act", "tools/ci.act"},
		Slots: []actumfile.Slot{
			{Name: "backend", Description: "Go API and database work"},
			{Name: "frontend", Description: "Web dashboard and checkout UI"},
			{Name: "reviewer", Description: "Code review and test triage"},
		},
		Roles: []actumfile.Role{
			{Name: "teammate", Allow: []string{"repo/search", "repo/diff", "ci/status"}, Sessions: []string{"backend", "frontend", "reviewer"}, PerHour: 120},
			{Name: "reviewer", Allow: []string{"repo/search", "ci/status"}, Sessions: []string{"reviewer"}, PerHour: actumfile.DefaultPerHour},
		},
	}
	if !reflect.DeepEqual(f, want) {
		t.Errorf("got  %#v\nwant %#v", f, want)
	}
}

func TestModeDefaultsFromTheAddress(t *testing.T) {
	const tail = "\nproject \"p\" {}\nrole \"r\" {}\n"
	relay := mustParse(t, "actumfile 1\ntransport { relay = \"https://r.example.com\" }"+tail, actumfile.Options{})
	if relay.Transport.Mode != actumfile.ModeRelay {
		t.Errorf("relay mode = %q", relay.Transport.Mode)
	}
	direct := mustParse(t, "actumfile 1\ntransport { url = \"https://door.example.com\" }"+tail, actumfile.Options{})
	if direct.Transport.Mode != actumfile.ModeDirect {
		t.Errorf("direct mode = %q", direct.Transport.Mode)
	}
	explicit := mustParse(t, "actumfile 1\ntransport {\n mode = \"relay\"\n relay = \"https://r.example.com\" }"+tail, actumfile.Options{})
	if string(relay.Canonical()) != string(explicit.Canonical()) {
		t.Errorf("leaving out mode changed the canonical text:\n%s\nvs\n%s", relay.Canonical(), explicit.Canonical())
	}
}

func TestCanonicalRoundTripsAndIgnoresLayout(t *testing.T) {
	f := mustParse(t, specExample, actumfile.Options{})
	c := f.Canonical()
	if len(c) == 0 || !strings.HasPrefix(string(c), "actumfile 1\n") {
		t.Fatalf("canonical text:\n%s", c)
	}
	back := mustParse(t, string(c), actumfile.Options{})
	if string(back.Canonical()) != string(c) {
		t.Errorf("Canonical is not stable:\n%s\nvs\n%s", c, back.Canonical())
	}
	// Same meaning, other layout: roles and slots reordered, lists reordered, comments and spacing changed.
	shuffled := `# other layout
actumfile 1
role "reviewer" { sessions = ["reviewer"]
  allow = ["ci/status", "repo/search"] per_hour = 60 }
slot "reviewer" { description = "Code review and test triage" }
role "teammate" { per_hour = 120 allow = ["ci/status", "repo/diff", "repo/search",] sessions = ["reviewer", "frontend", "backend"] }
slot "frontend" { description = "Web dashboard and checkout UI" }
slot "backend"  { description = "Go API and database work" }
load { files = ["tools/ci.act", "./tools/repo.act"] }
transport { relay = "https://relay.example.com" }
project "payments-api" { description = "Shared tools and coding sessions for the payments backend" }
`
	other := mustParse(t, shuffled, actumfile.Options{})
	if string(other.Canonical()) != string(c) {
		t.Errorf("layout changed the canonical text:\n%s\nvs\n%s", c, other.Canonical())
	}
	if strings.Contains(string(c), "The shape") || strings.Contains(string(c), "a role per") || strings.Contains(string(c), "#") {
		t.Errorf("canonical text keeps comments:\n%s", c)
	}
}

func TestCanonicalEscapesStrings(t *testing.T) {
	f := mustParse(t, "actumfile 1\nproject \"p\" { description = \"say \\\"hi\\\"\\n\\tback\\\\slash\" }\ntransport { relay = \"https://r.example.com\" }\nrole \"r\" {}\n", actumfile.Options{})
	if f.Project.Description != "say \"hi\"\n\tback\\slash" {
		t.Fatalf("description = %q", f.Project.Description)
	}
	back := mustParse(t, string(f.Canonical()), actumfile.Options{})
	if back.Project.Description != f.Project.Description {
		t.Errorf("round trip = %q", back.Project.Description)
	}
}

// valid is a minimal file the bad cases each break in one place.
func valid(project, transport, rest string) string {
	if project == "" {
		project = `project "p" {}`
	}
	if transport == "" {
		transport = `transport { relay = "https://r.example.com" }`
	}
	if rest == "" {
		rest = `role "r" {}`
	}
	return "actumfile 1\n" + project + "\n" + transport + "\n" + rest + "\n"
}

func TestParseRejects(t *testing.T) {
	cases := []struct {
		name, src, code string
		opt             actumfile.Options
	}{
		{"no version", "project \"p\" {}\n", "parse_error", actumfile.Options{}},
		{"version 2", strings.Replace(valid("", "", ""), "actumfile 1", "actumfile 2", 1), "unsupported_version", actumfile.Options{}},
		{"version = 1", strings.Replace(valid("", "", ""), "actumfile 1", "version = 1", 1), "parse_error", actumfile.Options{}},
		{"no project", "actumfile 1\ntransport { relay = \"https://r.example.com\" }\nrole \"r\" {}\n", "validation_error", actumfile.Options{}},
		{"two projects", valid("project \"a\" {}\nproject \"b\" {}", "", ""), "duplicate_name", actumfile.Options{}},
		{"no transport", "actumfile 1\nproject \"p\" {}\nrole \"r\" {}\n", "validation_error", actumfile.Options{}},
		{"no role", "actumfile 1\nproject \"p\" {}\ntransport { relay = \"https://r.example.com\" }\n", "validation_error", actumfile.Options{}},
		{"bad project name", valid(`project "Payments" {}`, "", ""), "bad_name", actumfile.Options{}},
		{"project without name", valid(`project {}`, "", ""), "parse_error", actumfile.Options{}},
		{"bad role name", valid("", "", `role "team-mate" {}`), "bad_name", actumfile.Options{}},
		{"bad slot name", valid("", "", "slot \"Back\" {}\nrole \"r\" {}"), "bad_name", actumfile.Options{}},
		{"duplicate role", valid("", "", "role \"r\" {}\nrole \"r\" {}"), "duplicate_name", actumfile.Options{}},
		{"duplicate field", valid(`project "p" { description = "a" description = "b" }`, "", ""), "duplicate_name", actumfile.Options{}},
		{"unknown block", valid("", "", "role \"r\" {}\nnetwork {}"), "unknown_field", actumfile.Options{}},
		{"unknown field", valid(`project "p" { owner = "me" }`, "", ""), "unknown_field", actumfile.Options{}},
		{"nested block", valid("", "", "sessions { slot \"b\" {} }\nrole \"r\" {}"), "unknown_field", actumfile.Options{}},
		{"string for int", valid("", "", `role "r" { per_hour = "60" }`), "validation_error", actumfile.Options{}},
		{"list for string", valid(`project "p" { description = ["a"] }`, "", ""), "validation_error", actumfile.Options{}},
		{"bool anywhere", valid(`project "p" { description = true }`, "", ""), "validation_error", actumfile.Options{}},
		{"per_hour 0", valid("", "", `role "r" { per_hour = 0 }`), "validation_error", actumfile.Options{}},
		{"per_hour 3601", valid("", "", `role "r" { per_hour = 3601 }`), "validation_error", actumfile.Options{}},
		{"bad mode", valid("", `transport { mode = "p2p" relay = "https://r.example.com" }`, ""), "validation_error", actumfile.Options{}},
		{"relay and url", valid("", `transport { relay = "https://r.example.com" url = "https://d.example.com" }`, ""), "validation_error", actumfile.Options{}},
		{"neither address", valid("", `transport { mode = "relay" }`, ""), "validation_error", actumfile.Options{}},
		{"relay mode with url", valid("", `transport { mode = "relay" url = "https://d.example.com" }`, ""), "validation_error", actumfile.Options{}},
		{"direct mode with relay", valid("", `transport { mode = "direct" relay = "https://r.example.com" }`, ""), "validation_error", actumfile.Options{}},
		{"plain http relay", valid("", `transport { relay = "http://r.example.com" }`, ""), "bad_relay", actumfile.Options{}},
		{"loopback without flag", valid("", `transport { relay = "http://127.0.0.1:8443" }`, ""), "bad_relay", actumfile.Options{}},
		{"remote http with flag", valid("", `transport { relay = "http://r.example.com" }`, ""), "bad_relay", actumfile.Options{AllowInsecureLocalRelay: true}},
		{"relay userinfo", valid("", `transport { relay = "https://u:p@r.example.com" }`, ""), "bad_relay", actumfile.Options{}},
		{"relay query", valid("", `transport { relay = "https://r.example.com/?k=1" }`, ""), "bad_relay", actumfile.Options{}},
		{"relay fragment", valid("", `transport { relay = "https://r.example.com/#x" }`, ""), "bad_relay", actumfile.Options{}},
		{"relay path", valid("", `transport { relay = "https://r.example.com/relay" }`, ""), "bad_relay", actumfile.Options{}},
		{"relay no host", valid("", `transport { relay = "https://" }`, ""), "bad_relay", actumfile.Options{}},
		{"door url query", valid("", `transport { url = "https://d.example.com/?x=1" }`, ""), "bad_relay", actumfile.Options{}},
		{"absolute load", valid("", "", "load { files = [\"/etc/x.act\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"drive load", valid("", "", "load { files = [\"C:/x.act\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"backslash root load", valid("", "", "load { files = [\"\\\\server\\\\x.act\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"dotdot load", valid("", "", "load { files = [\"../x.act\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"inner dotdot load", valid("", "", "load { files = [\"tools/../../x.act\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"glob load", valid("", "", "load { files = [\"tools/*.act\"] }\nrole \"r\" {}"), "wildcard", actumfile.Options{}},
		{"empty load path", valid("", "", "load { files = [\"\"] }\nrole \"r\" {}"), "path_escape", actumfile.Options{}},
		{"duplicate load", valid("", "", "load { files = [\"./a.act\", \"a.act\"] }\nrole \"r\" {}"), "duplicate_name", actumfile.Options{}},
		{"star allow", valid("", "", `role "r" { allow = ["*"] }`), "wildcard", actumfile.Options{}},
		{"agent star allow", valid("", "", `role "r" { allow = ["repo/*"] }`), "wildcard", actumfile.Options{}},
		{"bad allow shape", valid("", "", `role "r" { allow = ["repo.search"] }`), "validation_error", actumfile.Options{}},
		{"three part allow", valid("", "", `role "r" { allow = ["bob/repo/search"] }`), "validation_error", actumfile.Options{}},
		{"duplicate allow", valid("", "", `role "r" { allow = ["a/b", "a/b"] }`), "duplicate_name", actumfile.Options{}},
		{"unknown slot", valid("", "", "slot \"backend\" {}\nrole \"r\" { sessions = [\"frontend\"] }"), "unknown_slot", actumfile.Options{}},
		{"bad session name without slots", valid("", "", `role "r" { sessions = ["Front End"] }`), "unknown_slot", actumfile.Options{}},
		{"pair link", valid(`project "p" { description = "join: actum-pair://v1/abc.def" }`, "", ""), "secret_in_manifest", actumfile.Options{}},
		{"connect link", valid(`project "p" { description = "https://h.example.com/connect#tok" }`, "", ""), "secret_in_manifest", actumfile.Options{}},
		{"key-shaped token", valid(`project "p" { description = "bob is 7mN4kQ2xP9sV1bR8tY3wZ6cF5gH0jL2nM4pQ7rS9uVw" }`, "", ""), "secret_in_manifest", actumfile.Options{}},
		{"unterminated string", valid(`project "p" { description = "oops }`, "", ""), "parse_error", actumfile.Options{}},
		{"raw newline in string", valid("project \"p\" { description = \"a\nb\" }", "", ""), "parse_error", actumfile.Options{}},
		{"unknown escape", valid(`project "p" { description = "a\qb" }`, "", ""), "parse_error", actumfile.Options{}},
		{"negative number", valid("", "", `role "r" { per_hour = -5 }`), "parse_error", actumfile.Options{}},
		{"stray character", valid("", "", `role "r" { per_hour = 5; }`), "parse_error", actumfile.Options{}},
		{"bad utf8", valid(`project "p" { description = "`+"\xff"+`" }`, "", ""), "parse_error", actumfile.Options{}},
		{"too large", valid(`project "p" { description = "`+strings.Repeat("a b ", actumfile.MaxSize/4)+`" }`, "", ""), "too_large", actumfile.Options{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, es := actumfile.Parse("Actumfile", []byte(c.src), c.opt)
			if f != nil {
				t.Errorf("got a File despite errors %v", es)
			}
			if !slices.Contains(codes(es), c.code) {
				t.Errorf("codes %v, want %s (%v)", codes(es), c.code, es)
			}
			for _, e := range es {
				if e.Fix == "" {
					t.Errorf("%s has no fix: %v", e.Code, e)
				}
			}
		})
	}
}

// The zero-keys rule holds for every name that suggests trust or execution, as a block or as a field.
func TestForbiddenKeys(t *testing.T) {
	for _, k := range []string{"key", "keys", "hub_key", "token", "secret", "secrets", "invite", "peers", "members", "trust", "password", "exec", "run"} {
		for _, src := range []string{
			valid("", "", "role \"r\" {}\n"+k+" { x = \"y\" }"),
			valid("", "", "role \"r\" { "+k+" = \"y\" }"),
			valid(`project "p" { `+k+` = "y" }`, "", ""),
		} {
			f, es := actumfile.Parse("Actumfile", []byte(src), actumfile.Options{})
			if f != nil || !slices.Contains(codes(es), "forbidden_field") {
				t.Errorf("%s: codes %v", k, codes(es))
			}
		}
	}
}

func TestErrorsCarryPositions(t *testing.T) {
	_, es := actumfile.Parse("Actumfile", []byte(valid("", "", "role \"r\" {\n  per_hour = 0\n}")), actumfile.Options{})
	if len(es) == 0 || !strings.HasPrefix(es[0].Where, "Actumfile:") {
		t.Fatalf("errors %v", es)
	}
}

func TestParseCollectsEveryError(t *testing.T) {
	_, es := actumfile.Parse("Actumfile", []byte(valid(`project "Bad" {}`, "", `role "r" { per_hour = 0 allow = ["*"] }`)), actumfile.Options{})
	for _, want := range []string{"bad_name", "validation_error", "wildcard"} {
		if !slices.Contains(codes(es), want) {
			t.Errorf("codes %v lack %s", codes(es), want)
		}
	}
}

func TestLoopbackRelayWithFlag(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8443", "http://localhost:9000", "http://[::1]:7000"} {
		f := mustParse(t, valid("", `transport { relay = "`+u+`" }`, ""), actumfile.Options{AllowInsecureLocalRelay: true})
		if f.Transport.Relay != u {
			t.Errorf("relay = %q, want %q", f.Transport.Relay, u)
		}
	}
}

func TestByteOrderMarkIsAccepted(t *testing.T) {
	mustParse(t, "\ufeff"+valid("", "", ""), actumfile.Options{})
}
