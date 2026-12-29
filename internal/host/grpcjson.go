package host

import (
	"strconv"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/toxice/ostio-cli/internal/value"
)

// fromJSON turns the ProtoJSON form of a message into Ostio values where the two differ (design 5.11):
// 64-bit integers are strings there and int here, and a whole double looks like an int there.
func fromJSON(d protoreflect.MessageDescriptor, v any) any {
	switch d.FullName() {
	case "google.protobuf.Int64Value", "google.protobuf.UInt64Value":
		return toInt(v)
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return toFloat(v)
	case "google.protobuf.Struct", "google.protobuf.Value", "google.protobuf.ListValue", "google.protobuf.Any":
		return v // free-form JSON
	}
	o, ok := v.(*value.Object)
	if !ok {
		return v
	}
	fields := d.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		x, ok := o.Get(f.TextName())
		if !ok || x == nil {
			continue
		}
		switch {
		case f.IsMap():
			if m, ok := x.(*value.Object); ok {
				keys, vals := m.Entries()
				for j, k := range keys {
					m.Set(k, fieldFromJSON(f.MapValue(), vals[j]))
				}
			}
		case f.IsList():
			if l, ok := x.([]any); ok {
				for j := range l {
					l[j] = fieldFromJSON(f, l[j])
				}
			}
		default:
			o.Set(f.TextName(), fieldFromJSON(f, x))
		}
	}
	return o
}

func fieldFromJSON(f protoreflect.FieldDescriptor, v any) any {
	switch f.Kind() {
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return toInt(v)
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return toFloat(v)
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return fromJSON(f.Message(), v)
	}
	return v
}

// toInt keeps a number past the largest int as its digits, so none is lost.
func toInt(v any) any {
	if s, ok := v.(string); ok {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
	}
	return v
}

// toFloat leaves "NaN" and "Infinity" as text.
func toFloat(v any) any {
	if n, ok := v.(int64); ok {
		return float64(n)
	}
	return v
}
