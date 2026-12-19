package value

import "sync"

// Func is a callable value. Kind is "lambda", "fn" or "action". Body is the *ast.Lambda, *ast.Fn or *ast.Action.
// Env is the scope a lambda was written in (nil for fn and action).
type Func struct {
	Params []string
	Body   any
	Env    *Env
	Name   string
	Kind   string
}

// Env is one scope of variables. Parent is the enclosing scope. A read-only Env holds module constants.
// It has a lock because par runs lambdas on several goroutines over the same scopes.
type Env struct {
	mu     sync.RWMutex
	vars   map[string]any
	Parent *Env
	RO     bool
}

func NewEnv(parent *Env) *Env { return &Env{vars: map[string]any{}, Parent: parent} }

// Declare adds name to this scope, replacing a same-named variable of this scope.
func (e *Env) Declare(name string, v any) {
	e.mu.Lock()
	e.vars[name] = v
	e.mu.Unlock()
}

func (e *Env) Lookup(name string) (any, bool) {
	for s := e; s != nil; s = s.Parent {
		s.mu.RLock()
		v, ok := s.vars[name]
		s.mu.RUnlock()
		if ok {
			return v, true
		}
	}
	return nil, false
}

// Assign changes the nearest variable called name. found is false when there is none; ro is true when it is a constant.
func (e *Env) Assign(name string, v any) (found, ro bool) {
	for s := e; s != nil; s = s.Parent {
		s.mu.Lock()
		if _, ok := s.vars[name]; ok {
			if s.RO {
				s.mu.Unlock()
				return true, true
			}
			s.vars[name] = v
			s.mu.Unlock()
			return true, false
		}
		s.mu.Unlock()
	}
	return false, false
}

// Names lists every visible variable name, for "did you mean" hints.
func (e *Env) Names() []string {
	var out []string
	for s := e; s != nil; s = s.Parent {
		s.mu.RLock()
		for k := range s.vars {
			out = append(out, k)
		}
		s.mu.RUnlock()
	}
	return out
}

// MarshalJSON refuses: a function has no JSON form.
func (*Func) MarshalJSON() ([]byte, error) {
	return nil, errFuncJSON{}
}

type errFuncJSON struct{}

func (errFuncJSON) Error() string { return "a function cannot be turned into JSON" }
