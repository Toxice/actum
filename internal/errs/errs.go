// Package errs is the one error record every Ostio package returns across its boundary.
package errs

import (
	"fmt"
	"regexp"
)

// Snake is the one snake_case rule for names.
var Snake = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// Pos is a source position. Col counts characters, not bytes.
type Pos struct {
	File      string
	Line, Col int
}

func (p Pos) String() string { return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Col) }

// Error is the error record: what failed, how to fix it, and where.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Fix       string `json:"fix"`
	Where     string `json:"where"`
	Retryable bool   `json:"retryable"`
	Status    int    `json:"status,omitempty"`
	Warning   bool   `json:"warning,omitempty"`
}

func (e *Error) Error() string {
	s := e.Code + ": " + e.Message
	if e.Where != "" {
		s += " (" + e.Where + ")"
	}
	return s
}

func New(code, msg, fix string) *Error {
	return &Error{Code: code, Message: msg, Fix: fix}
}

func At(pos Pos, code, msg, fix string) *Error {
	e := New(code, msg, fix)
	e.Where = pos.String()
	return e
}
