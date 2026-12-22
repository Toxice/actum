package types

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

// Validate checks runtime value v against t and returns it coerced: a whole float64 becomes int64 for Int,
// an int64 becomes float64 for Float, and a duration string such as "30s" becomes a time.Duration.
// Extra record fields are kept. The input is never changed. path names where v sits ("$" for the root),
// and appears at the start of the error message, as in `$.rows[3].age: expected int, got str "12"`.
func Validate(t Type, v any, path string) (any, *errs.Error) {
	switch t := t.(type) {
	case *basic:
		return validateBasic(t, v, path)
	case *Optional:
		if v == nil {
			return nil, nil
		}
		return Validate(t.Inner, v, path)
	case *Enum:
		if s, ok := v.(string); ok {
			for _, x := range t.Values {
				if x == s {
					return v, nil
				}
			}
		}
		return nil, mismatch(t, v, path, "use one of: "+strings.Join(t.Values, ", "))
	case *List:
		xs, ok := v.([]any)
		if !ok {
			return nil, mismatch(t, v, path, "")
		}
		out := make([]any, len(xs))
		for i, x := range xs {
			c, err := Validate(t.Elem, x, path+"["+strconv.Itoa(i)+"]")
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	case *Map:
		o, ok := v.(*value.Object)
		if !ok {
			return nil, mismatch(t, v, path, "")
		}
		out := value.NewObject()
		ks, vs := o.Entries()
		for i, k := range ks {
			c, err := Validate(t.Elem, vs[i], path+"."+k)
			if err != nil {
				return nil, err
			}
			out.Set(k, c)
		}
		return out, nil
	case *Record:
		return validateRecord(t, v, path)
	}
	return v, nil // Func and anything unknown: nothing to check
}

func validateRecord(t *Record, v any, path string) (any, *errs.Error) {
	o, ok := v.(*value.Object)
	if !ok {
		return nil, mismatch(t, v, path, "")
	}
	declared := map[string]Field{}
	for _, f := range t.Fields {
		declared[f.Name] = f
		if _, has := o.Get(f.Name); !has && !f.Optional {
			return nil, errs.New("validation_error", fmt.Sprintf("%s: missing field %q (%s)", path, f.Name, f.T),
				fmt.Sprintf("add %q, or declare it optional in the type as %s: %s?", f.Name, f.Name, f.T))
		}
	}
	out := value.NewObject()
	ks, vs := o.Entries()
	for i, k := range ks {
		x := vs[i]
		if f, ok := declared[k]; ok && !(f.Optional && x == nil) {
			c, err := Validate(f.T, x, path+"."+k)
			if err != nil {
				return nil, err
			}
			x = c
		}
		out.Set(k, x) // extra fields pass through untouched
	}
	return out, nil
}

func validateBasic(t *basic, v any, path string) (any, *errs.Error) {
	switch t {
	case Any:
		return v, nil
	case Str:
		if _, ok := v.(string); ok {
			return v, nil
		}
	case Int:
		switch x := v.(type) {
		case int64:
			return x, nil
		case float64:
			if x == math.Trunc(x) && x >= -(1<<63) && x < 1<<63 {
				return int64(x), nil
			}
			return nil, mismatch(t, v, path, "use a whole number")
		}
	case Float:
		switch x := v.(type) {
		case float64:
			return x, nil
		case int64:
			return float64(x), nil
		}
	case Bool:
		if _, ok := v.(bool); ok {
			return v, nil
		}
	case Null:
		if v == nil {
			return nil, nil
		}
	case Duration:
		switch x := v.(type) {
		case time.Duration:
			return x, nil
		case string:
			if d, ok := parseDuration(x); ok {
				return d, nil
			}
			return nil, mismatch(t, v, path, "write a whole number and a unit, as in 500ms, 30s, 5m, 2h or 1d")
		}
	case Secret:
		if _, ok := v.(value.Secret); ok {
			return v, nil
		}
	}
	return nil, mismatch(t, v, path, "")
}

func mismatch(t Type, v any, path, fix string) *errs.Error {
	if fix == "" {
		fix = "change " + path + " to a value of type " + t.String()
	}
	return errs.New("validation_error", fmt.Sprintf("%s: expected %s, got %s", path, t, describe(v)), fix)
}

// describe names a value for an error message. A secret is never shown.
func describe(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		r := []rune(x)
		if len(r) > 40 {
			x = string(r[:40]) + "..."
		}
		return "str " + strconv.Quote(x)
	case int64:
		return fmt.Sprintf("int %d", x)
	case float64:
		return "float " + strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return fmt.Sprintf("bool %t", x)
	case time.Duration:
		return "duration " + x.String()
	case []any:
		return "list"
	case *value.Object:
		return "record"
	case value.Secret:
		return "secret"
	}
	return fmt.Sprintf("%T", v)
}

var durUnits = map[string]time.Duration{"ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}

// parseDuration reads the Actum duration form: a whole number plus ms, s, m, h or d.
func parseDuration(s string) (time.Duration, bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	unit, ok := durUnits[s[i:]]
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if !ok || err != nil || n > math.MaxInt64/int64(unit) {
		d, err := time.ParseDuration(s) // the Go text FormatDuration falls back to
		return d, err == nil
	}
	return time.Duration(n) * unit, true
}

// Assignable reports whether a value of type from may be used where to is expected.
// any fits both ways; a secret fits only a secret (spec 5.10); a plain str does not fit an enum.
func Assignable(from, to Type) bool {
	if from == Never {
		return true
	}
	if u, ok := from.(*Union); ok { // every alternative must fit
		for _, a := range u.Alts {
			if !Assignable(a, to) {
				return false
			}
		}
		return true
	}
	if from == Secret {
		return to == Secret
	}
	if from == Any || to == Any || from == to {
		return true
	}
	if u, ok := to.(*Union); ok {
		return slices.ContainsFunc(u.Alts, func(a Type) bool { return Assignable(from, a) })
	}
	if o, ok := to.(*Optional); ok {
		if from == Null {
			return true
		}
		if f, ok := from.(*Optional); ok {
			return Assignable(f.Inner, o.Inner)
		}
		return Assignable(from, o.Inner)
	}
	switch f := from.(type) {
	case *basic:
		return f == Int && to == Float
	case *Optional: // using a T? without a null check is not a check error (spec 5.3); the runtime validates
		return Assignable(f.Inner, to)
	case *List:
		t, ok := to.(*List)
		return ok && Assignable(f.Elem, t.Elem)
	case *Map:
		t, ok := to.(*Map)
		return ok && Assignable(f.Elem, t.Elem)
	case *Enum:
		if to == Str {
			return true
		}
		t, ok := to.(*Enum)
		if !ok {
			return false
		}
		for _, v := range f.Values {
			if !contains(t.Values, v) {
				return false
			}
		}
		return true
	case *Record:
		if m, ok := to.(*Map); ok { // a record literal and a map literal are both {...}
			for _, ff := range f.Fields {
				if !Assignable(ff.T, m.Elem) {
					return false
				}
			}
			return true
		}
		t, ok := to.(*Record)
		if !ok {
			return false
		}
		for _, tf := range t.Fields {
			ff, found := findField(f, tf.Name)
			switch {
			case !found:
				if !tf.Optional {
					return false
				}
			case ff.Optional && !tf.Optional, !Assignable(ff.T, tf.T):
				return false
			}
		}
		return true
	case *Func:
		t, ok := to.(*Func)
		if !ok || len(f.Params) != len(t.Params) || !Assignable(f.Ret, t.Ret) {
			return false
		}
		for i := range f.Params {
			if !Assignable(t.Params[i], f.Params[i]) { // parameters go the other way
				return false
			}
		}
		return true
	}
	return false
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func findField(r *Record, name string) (Field, bool) {
	for _, f := range r.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// Project keeps, at every depth, only the record fields t declares. any keeps everything (design 5.8).
func Project(t Type, v any) any {
	switch t := t.(type) {
	case *Optional:
		if v != nil {
			return Project(t.Inner, v)
		}
	case *Union:
		for _, a := range t.Alts {
			if _, err := Validate(a, v, "$"); err == nil {
				return Project(a, v)
			}
		}
	case *List:
		if xs, ok := v.([]any); ok {
			out := make([]any, len(xs))
			for i, x := range xs {
				out[i] = Project(t.Elem, x)
			}
			return out
		}
	case *Map:
		if o, ok := v.(*value.Object); ok {
			out := value.NewObject()
			ks, vs := o.Entries()
			for i, k := range ks {
				out.Set(k, Project(t.Elem, vs[i]))
			}
			return out
		}
	case *Record:
		if o, ok := v.(*value.Object); ok {
			out := value.NewObject()
			ks, vs := o.Entries()
			for i, k := range ks {
				if f, ok := findField(t, k); ok {
					out.Set(k, Project(f.T, vs[i]))
				}
			}
			return out
		}
	}
	return v
}
