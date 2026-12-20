package value

import "sync"

// frozenLists holds the first element of every frozen list. A list is a plain Go slice with no room for a
// flag, and an alias (let c = CONFIG.tags) shares the backing array, so the array's first element identifies it.
var frozenLists sync.Map // *any -> struct{}

// Freeze makes a record or list, and everything inside it, read-only. Module constants are frozen (spec 5.4).
func Freeze(v any) { freeze(v, 0) }

func freeze(v any, depth int) {
	if depth > MaxDepth {
		return
	}
	switch x := v.(type) {
	case *Object:
		x.mu.Lock()
		x.frozen = true
		x.mu.Unlock()
		_, vals := x.Entries()
		for _, c := range vals {
			freeze(c, depth+1)
		}
	case []any:
		if len(x) > 0 {
			frozenLists.Store(&x[0], struct{}{})
		}
		for _, c := range x {
			freeze(c, depth+1)
		}
	}
}

// IsFrozen reports whether v is a frozen record or list.
func IsFrozen(v any) bool {
	switch x := v.(type) {
	case *Object:
		x.mu.RLock()
		defer x.mu.RUnlock()
		return x.frozen
	case []any:
		if len(x) > 0 {
			_, ok := frozenLists.Load(&x[0])
			return ok
		}
	}
	return false
}
