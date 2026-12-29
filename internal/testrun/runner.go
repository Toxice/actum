// Package testrun runs the `test` blocks of a program against a mock host (design 5.10).
package testrun

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/value"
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

// Run runs the tests of the entry file; a used file's tests are ignored (design 5.6).
func Run(p *program.Program) Report {
	var rep Report
	for _, t := range p.Tests {
		res, _ := runTest(p, t)
		rep.Results = append(rep.Results, res)
		if res.OK {
			rep.Passed++
		} else {
			rep.Failed++
		}
	}
	return rep
}

// runTest runs one test with its own host and runtime, and returns the host so tests can look at its Calls.
func runTest(p *program.Program, t *ast.Test) (Result, *MockHost) {
	h := newMockHost(p.Dir)
	rt := interp.New(p, h)
	defer rt.Close()
	rt.NoScrub = true
	for _, name := range program.LLMKeys {
		if !p.Secrets[name] {
			rt.Secrets[name] = "test" // mock LLM needs no real key
		}
	}
	rt.SetRetrySleep(func(time.Duration) {}) // retries happen, but nobody waits
	res := Result{Name: t.Name, File: p.Entry.Path}
	err := run(context.Background(), rt, h, t)
	if err != nil {
		c := *err
		if name, ok := strings.CutPrefix(c.Message, "the secret "); ok && c.Code == "missing_secret" {
			c.Fix = `add: mock secret ` + strings.Fields(name)[0] + ` = "test"`
		}
		if name, ok := strings.CutPrefix(c.Message, "the setting "); ok && c.Code == "missing_setting" {
			c.Fix = `add: mock setting ` + strings.Fields(name)[0] + ` = "test"`
		}
		res.Err = &c
	}
	res.OK = err == nil
	return res, h
}

// run applies every mock of the test, then runs its call and expect lines in order.
func run(ctx context.Context, rt *interp.Runtime, h *MockHost, t *ast.Test) *errs.Error {
	// secrets, settings, NOW, UUID and caller go first, so the values of the other mocks may use them
	first := func(l ast.TestLine) bool {
		return slices.Contains([]string{"secret", "setting", "NOW", "UUID", "caller"}, l.Target)
	}
	for _, early := range []bool{true, false} {
		for _, l := range t.Lines {
			if l.Kind == "mock" && first(l) == early {
				if l.Target == "caller" { // not the host's: it travels in the context of every later line
					name, err := mockCaller(ctx, rt, l)
					if err != nil {
						return err
					}
					ctx = interp.WithCaller(ctx, name)
				} else if err := applyMock(ctx, rt, h, l); err != nil {
					return err
				}
			}
		}
	}
	for _, l := range t.Lines {
		var err *errs.Error
		switch l.Kind {
		case "call":
			_, err = rt.TestLine(ctx, l.X)
		case "expect":
			err = expect(ctx, rt, l)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func mockCaller(ctx context.Context, rt *interp.Runtime, l ast.TestLine) (string, *errs.Error) {
	var v any
	if l.HasValue {
		var err *errs.Error
		if v, err = rt.TestLine(ctx, l.X); err != nil {
			return "", err
		}
	}
	name, ok := v.(string)
	if !ok {
		return "", errs.At(l.Pos, "type_error", "mock caller needs text", `write mock caller = "dana"`)
	}
	return name, nil
}

const expectFix = "check the values the condition compares; LOG() them to see what they are"

func expect(ctx context.Context, rt *interp.Runtime, l ast.TestLine) *errs.Error {
	failed := func(msg, fix string) *errs.Error {
		return errs.At(l.Pos, "expect_failed", msg, fix)
	}
	if l.FailCode != "" {
		v, err := rt.TestLine(ctx, l.X)
		switch {
		case err == nil:
			return failed(l.Src+": want the error "+strconv.Quote(l.FailCode)+", got no error: "+show(v), "make the call fail, or expect its result")
		case err.Code != l.FailCode:
			return failed(l.Src+": want the error "+strconv.Quote(l.FailCode)+", got "+strconv.Quote(err.Code)+": "+err.Message, err.Fix)
		}
		return nil
	}
	b, ok := l.X.(*ast.Binary)
	if !ok || !slices.Contains([]string{"==", "!=", "<", "<=", ">", ">="}, b.Op) {
		v, err := rt.TestLine(ctx, l.X)
		if err != nil {
			return err
		}
		switch v {
		case true:
			return nil
		case false:
			return failed(l.Src, expectFix)
		}
		return errs.At(l.Pos, "type_error", "expect needs a condition, got "+show(v), "compare the value, as in expect x == 1")
	}
	// the two sides are evaluated here, once, so the message can show both
	left, err := rt.TestLine(ctx, b.L)
	if err != nil {
		return err
	}
	right, err := rt.TestLine(ctx, b.R)
	if err != nil {
		return err
	}
	res, err := interp.Binary(b.Op, left, right)
	if err != nil {
		c := *err
		c.Where = l.Pos.String()
		return &c
	}
	if res == true {
		return nil
	}
	return failed(l.Src+" (left: "+show(left)+", right: "+show(right)+")", expectFix)
}

func show(v any) string {
	b, err := value.Marshal(v)
	if err != nil {
		return "<value larger than 10 MB>"
	}
	return string(b)
}

func applyMock(ctx context.Context, rt *interp.Runtime, h *MockHost, l ast.TestLine) *errs.Error {
	var v any
	if l.HasValue {
		var err *errs.Error
		if v, err = rt.TestLine(ctx, l.X); err != nil { // once per test: every call gets the same value
			return err
		}
	}
	text := func() (string, *errs.Error) {
		s, ok := v.(string)
		if !ok {
			return "", errs.At(l.Pos, "type_error", "mock "+l.Target+" needs text", `write the value as a string, for example "test"`)
		}
		return s, nil
	}
	var fails *errs.Error
	if l.FailCode != "" {
		what := l.Target
		if what == "secret" || what == "setting" {
			what += " " + l.Pattern
		}
		fails = errs.New(l.FailCode, "the mock of "+what+" failed", "this failure comes from a mock in the test; change or remove the mock to see the real path")
		fails.Retryable = l.FailCode == "timeout"
	}
	switch l.Target {
	case "secret":
		if fails != nil {
			rt.FailSecret(l.Pattern, fails)
			return nil
		}
		s, err := text()
		if err != nil {
			return err
		}
		rt.Secrets[l.Pattern] = s
		return nil
	case "setting":
		var err *errs.Error
		if fails != nil {
			err = rt.FailSetting(l.Pattern, fails)
		} else {
			err = rt.SetSetting(l.Pattern, v)
		}
		if err != nil {
			err.Where = l.Pos.String()
			return err
		}
		return nil
	}
	m := mock{target: l.Target, pattern: l.Pattern, val: v}
	if fails != nil {
		m.fail = fails
	} else if l.Target == "NOW" {
		s, err := text()
		if err != nil {
			return err
		}
		now, perr := time.Parse(time.RFC3339, s)
		if perr != nil {
			return errs.At(l.Pos, "validation_error", "mock NOW needs an RFC 3339 time, got "+strconv.Quote(s), `write it like "2026-01-01T09:00:00Z"`)
		}
		h.now = now
	} else if l.Target == "UUID" {
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		}
		for _, x := range list {
			s, ok := x.(string)
			if !ok {
				return errs.At(l.Pos, "type_error", "mock UUID needs a str or a list of str", `write mock UUID = ["id-1", "id-2"]`)
			}
			h.uuids = append(h.uuids, s)
		}
	}
	if l.Target == "KV" { // a seed, not an answer: the store is real from here on
		if m.fail != nil {
			h.store.fail[l.Pattern] = m.fail
			return nil
		}
		if err := h.store.Set(l.Pattern, v); err != nil {
			return value.AsErr(err, errs.New("type_error", err.Error(), "seed plain data only"))
		}
		return nil
	}
	h.mocks = append(h.mocks, m)
	return nil
}
