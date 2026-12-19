// Package value holds the runtime values of Actum. A value is one of: nil, bool, int64, float64, string,
// []any, *Object, Secret, time.Duration, or a function value (added by the interpreter).
package value

import (
	"bytes"
	"encoding/json"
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
		vb, err := json.Marshal(o.M[k])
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

// Secret is a secret value. Its text is unexported, so it prints and marshals as ***; only Reveal returns it (spec 5.10).
type Secret struct {
	Name string
	v    string
}

func NewSecret(name, v string) Secret { return Secret{Name: name, v: v} }

func (s Secret) Reveal() string               { return s.v }
func (s Secret) String() string               { return "***" }
func (s Secret) GoString() string             { return "***" } // keeps %#v from printing the field
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }
