package testrun

import (
	"context"
	"sort"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/interp"
	"github.com/toxice/actum/internal/v1/program"
)

type Result struct {
	Name string
	OK   bool
	Err  *errs.Error
	File string
}

type Report struct {
	Results        []Result
	Passed, Failed int
}

func sortStrings(s []string) { sort.Strings(s) }

// Run runs every test of every loaded file (the entry file's and those of the files it uses).
func Run(p *program.Program) Report {
	var rep Report
	for _, f := range p.Files {
		for _, t := range f.Tests {
			res, _ := runTest(p, f, t)
			rep.Results = append(rep.Results, res)
			if res.OK {
				rep.Passed++
			} else {
				rep.Failed++
			}
		}
	}
	return rep
}

// runTest runs one test with its own host and runtime, and returns the host so tests can look at its Calls.
func runTest(p *program.Program, f *ast.File, t ast.Test) (Result, *MockHost) {
	h := newMockHost(p.Dir)
	rt := interp.New(p, h)
	defer rt.Close()
	rt.SetRetrySleep(func(time.Duration) {}) // retries happen, but nobody waits
	res := Result{Name: t.Name, File: f.Path}
	ctx := context.Background()

	// Secrets are scrubbed like real ones. A declared secret with no mock (and the implicit LLM key) gets a
	// placeholder, so tests that only mock the network still run (the spec's own example does this).
	secrets := map[string]string{}
	setSecrets := func() {
		rt.LoadSecrets()
		names := []string{interp.LLMKeyName}
		for name := range p.Secrets {
			names = append(names, name)
		}
		for _, name := range names {
			if _, ok := rt.Secrets[name]; !ok {
				rt.Secrets[name] = "test-" + name
			}
		}
		for k, v := range secrets {
			rt.Secrets[k] = v
		}
	}
	setSecrets()
	// Mocks of secrets, env, time and uuid go first, so the values of the other mocks can use them.
	var body []ast.Stmt
	var later []*ast.Mock
	for _, s := range t.Body.Stmts {
		m, ok := s.(*ast.Mock)
		if !ok {
			body = append(body, s)
			continue
		}
		switch m.Target {
		case "secret", "env", "time", "uuid":
			if err := applyMock(ctx, rt, h, m, secrets); err != nil {
				res.Err = err
				return res, h
			}
		default:
			later = append(later, m)
		}
	}
	setSecrets()
	for _, m := range later {
		if err := applyMock(ctx, rt, h, m, secrets); err != nil {
			res.Err = err
			return res, h
		}
	}
	_, res.Err = rt.RunScript(ctx, &ast.File{Path: f.Path, Stmts: body})
	res.OK = res.Err == nil
	return res, h
}

func applyMock(ctx context.Context, rt *interp.Runtime, h *MockHost, m *ast.Mock, secrets map[string]string) *errs.Error {
	eval := func(x ast.Expr) (any, *errs.Error) { return rt.Eval(ctx, x) }
	str := func(x ast.Expr) (string, *errs.Error) {
		v, err := eval(x)
		if err != nil {
			return "", err
		}
		s, ok := v.(string)
		if !ok {
			return "", errs.At(m.Pos, "type_error", "this mock needs text", `write the value as a string, for example "test"`)
		}
		return s, nil
	}
	switch m.Target {
	case "secret", "env", "time":
		s, err := str(m.Values[0])
		if err != nil {
			return err
		}
		switch m.Target {
		case "secret":
			secrets[m.Pattern] = s
		case "env":
			h.env[m.Pattern] = s
		default:
			t, perr := time.Parse(time.RFC3339, s)
			if perr != nil {
				return errs.At(m.Pos, "validation_error", "mock time needs an RFC 3339 time, got "+s, `write it like "2026-01-01T09:00:00Z"`)
			}
			h.now = t
		}
		return nil
	case "uuid":
		for _, x := range m.Values {
			s, err := str(x)
			if err != nil {
				return err
			}
			h.uuids = append(h.uuids, s)
		}
		return nil
	}
	mk := mock{kind: m.Target, pattern: m.Pattern}
	if m.FailCode != nil {
		code, err := str(m.FailCode)
		if err != nil {
			return err
		}
		msg, err := str(m.FailMsg)
		if err != nil {
			return err
		}
		mk.fail = errs.At(m.Pos, code, msg, "this failure comes from a mock in the test; change or remove the mock to see the real path")
		mk.fail.Retryable = code == "timeout"
	} else {
		v, err := eval(m.Values[0]) // once per test: every call gets the same value
		if err != nil {
			return err
		}
		mk.val = v
	}
	h.mocks = append(h.mocks, mk)
	return nil
}
