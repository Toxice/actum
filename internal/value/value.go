// Package value holds the runtime values of Actum. A value is one of: nil, bool, int64, float64, string,
// []any, *Object, Secret, time.Duration, or a function value (added by the interpreter).
package value

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
)

// Object is a record or map: string keys that keep their insertion order.
type Object struct {
	Keys []string
	M    map[string]any
}

func NewObject() *Object { return &Object{M: map[string]any{}} }

// Set adds a key at the end, or replaces the value of an existing key in place.
func (o *Object) Set(k string, v any) {
	if _, ok := o.M[k]; !ok {
		o.Keys = append(o.Keys, k)
	}
	o.M[k] = v
}

func (o *Object) Get(k string) (any, bool) {
	v, ok := o.M[k]
	return v, ok
}

// MarshalJSON writes the keys in insertion order.
func (o *Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.Keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := Marshal(o.M[k])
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
func Marshal(v any) ([]byte, error) {
	switch x := v.(type) {
	case time.Duration:
		return json.Marshal(FormatDuration(x))
	case []any:
		var b bytes.Buffer
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			eb, err := Marshal(e)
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
