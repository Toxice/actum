package testrun

import (
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/value"
	"runtime"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/v1/program"
)

func load(t *testing.T, name string) *program.Program {
	t.Helper()
	p, errs := program.Load("testdata/" + name)
	if len(errs) > 0 {
		t.Fatalf("load %s: %v", name, errs)
	}
	return p
}

func TestRunnerSpecExample(t *testing.T) {
	r := Run(load(t, "spec.act"))
	if r.Passed != 1 || r.Failed != 0 {
		t.Fatalf("report = %+v, first error %v", r, r.Results[0].Err)
	}
}

func TestNotMocked(t *testing.T) {
	r := Run(load(t, "notmocked.act"))
	e := r.Results[0].Err
	if r.Failed != 1 || e == nil || e.Code != "not_mocked" {
		t.Fatalf("got %+v err %v", r, e)
	}
	if !strings.Contains(e.Fix, `add: mock http.get "example.com/x"`) {
		t.Errorf("fix = %q", e.Fix)
	}
}

func TestExpectMessage(t *testing.T) {
	r := Run(load(t, "expect.act"))
	if r.Passed != 1 || r.Failed != 1 {
		t.Fatalf("report = %+v", r)
	}
	e := r.Results[0].Err
	if e == nil || e.Code != "expect_failed" || e.Message != "expect 1 + 1 == 3 (left: 2, right: 3)" {
		t.Fatalf("err = %+v", e)
	}
}

func TestMockFail(t *testing.T) {
	p := load(t, "retry.act")
	res, h := runTest(p, p.Entry, p.Tests[0])
	if res.OK || res.Err == nil || res.Err.Code != "timeout" {
		t.Fatalf("result = %+v", res)
	}
	if len(h.Calls) != 3 {
		t.Fatalf("calls = %v, want 3 attempts", h.Calls)
	}
}

func TestMockTimeUUIDEnv(t *testing.T) {
	r := Run(load(t, "misc.act"))
	for _, x := range r.Results {
		if !x.OK {
			t.Errorf("%s failed: %v", x.Name, x.Err)
		}
	}
	if len(r.Results) != 2 {
		t.Fatalf("results = %d", len(r.Results))
	}
}

func TestFixtureRead(t *testing.T) {
	r := Run(load(t, "fixture.act"))
	if r.Passed != 2 {
		t.Fatalf("report = %+v, err %v", r, r.Results[0].Err)
	}
}

func TestStoreIsolatedPerTest(t *testing.T) {
	r := Run(load(t, "store.act"))
	if r.Passed != 2 {
		t.Fatalf("report = %+v, err %v", r, r.Results[0].Err)
	}
}

func TestUsedFilesTestsRun(t *testing.T) {
	r := Run(load(t, "uses.act"))
	if r.Passed != 2 || r.Results[0].File != "lib.act" || r.Results[1].File != "uses.act" {
		t.Fatalf("report = %+v", r)
	}
}

func TestMocksFile(t *testing.T) {
	r := Run(load(t, "mocks.act"))
	want := map[string]string{ // test name -> "" for pass, or the expected error code
		"llm mock is reachable":                   "",
		"run mock matches by name":                "",
		"mcp mock returns a fresh copy each call": "",
		"mock value may use a secret":             "",
		"mock value with env":                     "",
		"non-string run out is a type error":      "type_error",
		"mock inside try":                         "internal_error",
	}
	for _, x := range r.Results {
		code, known := want[x.Name]
		if !known {
			t.Errorf("unexpected test %q", x.Name)
		} else if code == "" && !x.OK {
			t.Errorf("%s failed: %v", x.Name, x.Err)
		} else if code != "" && (x.Err == nil || x.Err.Code != code || x.Err.Fix == "") {
			t.Errorf("%s: err = %v, want code %s with a fix", x.Name, x.Err, code)
		} else if x.Name == "mock inside try" && !strings.Contains(x.Err.Message, "top level") {
			t.Errorf("message = %q", x.Err.Message)
		}
	}
}

func TestNotMockedFixes(t *testing.T) {
	h := newMockHost(".")
	_, err := h.Run(nil, host.RunRequest{Cmd: "/usr/bin/python"})
	check := func(err error, want string) {
		t.Helper()
		e, _ := err.(*errs.Error)
		if e == nil || e.Code != "not_mocked" || e.Fix != "add: mock "+want {
			t.Errorf("err = %v, want fix %q", err, want)
		}
	}
	check(err, `run "python"`)
	_, err = h.MCP(nil, "gh", "create", nil)
	check(err, "mcp gh.create -> value")
	_, err = h.LLM(nil, host.LLMRequest{})
	check(err, "llm -> value")
}

func TestRunMockMatchesLikePerms(t *testing.T) {
	h := newMockHost(".")
	h.mocks = []mock{{kind: "run", pattern: "python", val: value.NewObject()}}
	cmds := []string{"python", "/usr/bin/python", `C:\py\python`}
	if runtime.GOOS == "windows" {
		cmds = append(cmds, `C:\py\PYTHON.EXE`)
	}
	for _, c := range cmds {
		if _, err := h.Run(nil, host.RunRequest{Cmd: c}); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
}
