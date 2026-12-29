package ast

import (
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

// ---- top-level blocks (design 5.6) ----

// File is one parsed .act file.
type File struct {
	Path      string
	Uses      []Use
	Servers   []*Server
	Secrets   []Secret
	Settings  []Setting
	Types     []TypeDecl
	APIs      []*API
	MCPs      []*MCP
	LLMs      []*LLM
	Actions   []*Action // actions, scripts and hooks, told apart by Kind
	Schedules []*Schedule
	Webhooks  []*Webhook
	Tests     []*Test
}

type Use struct {
	Pos  errs.Pos
	Path string
}

type Server struct {
	Pos        errs.Pos
	Name, Desc string
	CodeMode   bool
	A2A        *A2A
	Model      string   // the LLM model of the whole program
	ModelPos   errs.Pos // zero when model is not written
}

// A2A is the server block's a2a. "action = x" is read as Actions of one; Turns is 20 when not written.
type A2A struct {
	Pos            errs.Pos
	Actions        []string // nil when neither action nor actions is written
	Version        string
	Turns          int
	Tags, Examples []string
}

type Secret struct {
	Pos  errs.Pos
	Name string
}

type Setting struct {
	Pos        errs.Pos
	Name       string
	Default    any
	HasDefault bool
}

type TypeDecl struct {
	Pos  errs.Pos
	Name string
	Type TypeExpr
}

type API struct {
	Pos        errs.Pos
	Name, Base string
	Auth       Expr
	Headers    *Record
	Timeout    time.Duration
}

// MCP Kind is "stdio" or "http"; Target is the command line or the URL; Auth is a secret name or "".
type MCP struct {
	Pos                      errs.Pos
	Name, Kind, Target, Auth string
}

// LLM adds a model vendor that speaks OpenAI's chat format. Auth is a secret name or "".
type LLM struct {
	Pos              errs.Pos
	Name, Base, Auth string
}

// Action is an action, a script or a hook. Input is nil without an input block; Output is nil without an output.
type Action struct {
	Pos              errs.Pos
	Kind, Name, Desc string
	Input            []Field
	Output           TypeExpr
	Timeout          time.Duration
	Allows           []Allow
	Body             Expr
	On, Match        string // hooks
	Fail             string // hooks: "", "open" or "closed"
}

type Field struct {
	Pos     errs.Pos
	Name    string
	Type    TypeExpr
	Default Expr
	Desc    string
}

type Schedule struct {
	Pos              errs.Pos
	Name             string
	Every            time.Duration
	At, Cron, Action string
	With             *Record
}

// Webhook Token is the secret name, "" when missing (the checker reports it).
type Webhook struct {
	Pos                 errs.Pos
	Path, Token, Action string
}

type Test struct {
	Pos   errs.Pos
	Name  string
	Lines []TestLine
}

// TestLine Kind is "mock", "call" or "expect". For a mock, Target is the step, "secret" or "setting", Pattern its
// quoted argument or name, and X the value when HasValue. Src is the source text, for failure messages.
type TestLine struct {
	Pos                   errs.Pos
	Kind, Target, Pattern string
	X                     Expr
	HasValue              bool
	FailCode, Src         string
}
