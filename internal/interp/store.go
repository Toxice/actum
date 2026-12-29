package interp

import (
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
)

// holds are the key locks of one scope: an action call, or one map item. Only that scope writes them; the
// scopes under it read them while it waits for them, so no mutex is needed.
type holds struct {
	parent *holds
	m      map[string]*hold
}

type hold struct {
	release func()
	under   host.KeyLocks // the scopes under the holder take turns on this, not on the store's lock
}

// hold takes key for the current scope. A key this scope holds is taken already; a key an ancestor holds is
// shared with its siblings only, so an action never waits for itself (design 5.9).
func (f *frame) hold(key string) *errs.Error {
	if f.holds.m[key] != nil {
		return nil
	}
	h, err := f.host()
	if err != nil {
		return err
	}
	lock := h.Store().Lock
	for p := f.holds.parent; p != nil; p = p.parent {
		if a := p.m[key]; a != nil {
			lock = a.under.Lock
			break
		}
	}
	release, lerr := lock(f.ctx, key)
	if lerr != nil {
		return f.hostErr(lerr)
	}
	if f.holds.m == nil {
		f.holds.m = map[string]*hold{}
	}
	f.holds.m[key] = &hold{release: release}
	return nil
}

func (h *holds) drop(key string) {
	if x := h.m[key]; x != nil {
		delete(h.m, key)
		x.release()
	}
}

// release ends a scope.
func (h *holds) release() {
	for key := range h.m {
		h.drop(key)
	}
}

func init() {
	effects["KV"] = kvStep
	effects["SAVE"] = saveStep
}

func (f *frame) key(s *ast.Step) (string, host.Store, *errs.Error) {
	k, err := arg[string](f, s, 0, "a key in quotes")
	if err != nil {
		return "", nil, err
	}
	h, err := f.host()
	if err != nil {
		return "", nil, err
	}
	return k, h.Store(), nil
}

func kvStep(f *frame, s *ast.Step) (any, *errs.Error) {
	k, st, err := f.key(s)
	if err != nil {
		return nil, err
	}
	var def any
	if len(s.Args) > 1 { // before the lock: a default that is fetched must not hold it
		if def, err = f.eval(s.Args[1].Value); err != nil {
			return nil, err
		}
	}
	if f.rt.locks[s] {
		if err := f.hold(k); err != nil {
			return nil, err
		}
	}
	v, ok, gerr := st.Get(k)
	if gerr != nil {
		return nil, f.hostErr(gerr)
	}
	if !ok {
		return def, nil
	}
	return v, nil
}

// saveStep writes _ under the key's lock and then lets the lock go.
func saveStep(f *frame, s *ast.Step) (any, *errs.Error) {
	k, st, err := f.key(s)
	if err != nil {
		return nil, err
	}
	if err := f.hold(k); err != nil {
		return nil, err
	}
	defer f.holds.drop(k)
	if err := f.check(); err != nil { // the key, the value or the lock may have outlasted the call
		return nil, err
	}
	if serr := st.Set(k, f.it); serr != nil {
		return nil, f.hostErr(serr)
	}
	return f.it, nil
}
