package testrun

import (
	"strings"
	"testing"

	"github.com/toxice/actum/internal/program"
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
