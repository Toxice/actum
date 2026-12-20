// Package value holds the runtime values of Actum. A value is one of: nil, bool, int64, float64, string,
// []any, *Object, Secret, time.Duration, or a function value (added by the interpreter).
package value

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"
)

// Object is a record or map: string keys that keep their insertion order. It is safe for concurrent use
// (par lambdas may share one); read it only through the methods, never through the fields.
type Object struct {
	mu     sync.RWMutex
	Keys   []string
	M      map[string]any
	frozen bool   // read-only: part of a module constant
	Kind   string // "" for a plain record; "run" for a run() result (it has .json()), "basic" for basic(user, pass)
}

func NewObject() *Object { return &Object{M: map[string]any{}} }

// Set adds a key at the end, or replaces the value of an existing key in place.
func (o *Object) Set(k string, v any) {
	o.mu.Lock()
	if _, ok := o.M[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.M[k] = v
	o.mu.Unlock()
}

func (o *Object) Get(k string) (any, bool) {
	o.mu.RLock()
	v, ok := o.M[k]
	o.mu.RUnlock()
	return v, ok
}

// Len is the number of keys.
func (o *Object) Len() int {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return len(o.Keys)
}

// Entries returns a snapshot of the keys (in order) and their values.
func (o *Object) Entries() ([]string, []any) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	ks := append([]string(nil), o.Keys...)
	vs := make([]any, len(ks))
	for i, k := range ks {
		vs[i] = o.M[k]
	}
	return ks, vs
}

// MaxDepth is how deeply values may nest before Marshal (and the interpreter's deep walks) give up.
// It stops cycles such as a.me = a, which would overflow the stack.
const MaxDepth = 1000

var ErrTooDeep = errors.New("value is nested too deeply, or contains itself")

// MarshalJSON writes the keys in insertion order.
func (o *Object) MarshalJSON() ([]byte, error) { return marshalObject(o, 0) }

func marshalObject(o *Object, depth int) ([]byte, error) {
	if depth > MaxDepth {
		return nil, ErrTooDeep
	}
	ks, vs := o.Entries() // the lock is not held while children are written
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range ks {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := marshal(vs[i], depth+1)
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Secret is a secret value. The text sits behind a pointer, so no fmt verb (%d, %t, ...) can print it, and it
// marshals as ***; only Reveal returns it (spec 5.10).
type Secret struct {
	Name string
	v    *string
}

func NewSecret(name, v string) Secret { return Secret{Name: name, v: &v} }

func (s Secret) Reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}
func (s Secret) String() string               { return "***" }
func (s Secret) GoString() string             { return "***" } // keeps %#v from printing the field
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }

// Marshal is json.Marshal for values: a duration is written as its Actum text ("30s"), also inside lists and objects.
func Marshal(v any) ([]byte, error) { return marshal(v, 0) }

func marshal(v any, depth int) ([]byte, error) {
	if depth > MaxDepth {
		return nil, ErrTooDeep
	}
	switch x := v.(type) {
	case *Object:
		return marshalObject(x, depth)
	case time.Duration:
		return json.Marshal(FormatDuration(x))
	case []any:
		var b bytes.Buffer
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			eb, err := marshal(e, depth+1)
			if err != nil {
				return nil, err
			}
			b.Write(eb)
		}
		b.WriteByte(']')
		return b.Bytes(), nil
	}
	return json.Marshal(v)
}

// FormatDuration writes d in the largest unit that divides it exactly (1d, 90s, 1500ms), the form of a duration literal.
// A duration with a fraction of a millisecond has no literal form and falls back to Go's text.
func FormatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	for _, u := range []struct {
		name string
		d    time.Duration
	}{{"d", 24 * time.Hour}, {"h", time.Hour}, {"m", time.Minute}, {"s", time.Second}, {"ms", time.Millisecond}} {
		if d%u.d == 0 {
			return strconv.FormatInt(int64(d/u.d), 10) + u.name
		}
	}
	return d.String()
}
