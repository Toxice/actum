package grpcschema

import (
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/toxice/ostio-cli/internal/types"
)

// typeBudget bounds how many fields one type spells out; messages that share messages grow exponentially.
const typeBudget = 2000

// MessageType is the Ostio type of a message as a response gives it (design 5.11). A message inside itself,
// and one whose fields no longer fit the budget, is any: a record always has all its fields.
func MessageType(d protoreflect.MessageDescriptor) types.Type {
	b := &builder{on: map[protoreflect.FullName]bool{}, left: typeBudget}
	return b.message(d)
}

type builder struct {
	on   map[protoreflect.FullName]bool
	left int
}

// WellKnown is the type of a message that JSON writes in its own way, or nil for an ordinary one.
func WellKnown(d protoreflect.MessageDescriptor) types.Type {
	opt := func(t types.Type) types.Type { return &types.Optional{Inner: t} }
	switch d.FullName() {
	case "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.FieldMask":
		return types.Str
	case "google.protobuf.StringValue", "google.protobuf.BytesValue":
		return opt(types.Str)
	case "google.protobuf.Int32Value", "google.protobuf.UInt32Value", "google.protobuf.Int64Value", "google.protobuf.UInt64Value":
		return opt(types.Int)
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return opt(types.Float)
	case "google.protobuf.BoolValue":
		return opt(types.Bool)
	case "google.protobuf.Struct":
		return &types.Map{Elem: types.Any}
	case "google.protobuf.ListValue":
		return &types.List{Elem: types.Any}
	case "google.protobuf.Value", "google.protobuf.Any":
		return types.Any
	}
	return nil
}

func (b *builder) message(d protoreflect.MessageDescriptor) types.Type {
	if t := WellKnown(d); t != nil {
		return t
	}
	fields := d.Fields()
	if b.on[d.FullName()] || b.left < fields.Len() {
		return types.Any
	}
	b.left -= fields.Len() // taken first, so that what a field holds cannot use up its siblings' share
	b.on[d.FullName()] = true
	defer delete(b.on, d.FullName())
	r := &types.Record{}
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		var t types.Type
		switch {
		case f.IsMap():
			t = &types.Map{Elem: b.field(f.MapValue())}
		case f.IsList():
			t = &types.List{Elem: b.field(f)}
		default:
			t = b.field(f)
		}
		oneof := f.ContainingOneof() != nil && !f.ContainingOneof().IsSynthetic()
		// an unset message or `optional` field is null
		unset := f.HasOptionalKeyword() || !f.IsList() && !f.IsMap() && f.Message() != nil
		if _, already := t.(*types.Optional); unset && !oneof && !already && t != types.Any {
			t = &types.Optional{Inner: t}
		}
		r.Fields = append(r.Fields, types.Field{Name: f.TextName(), T: t, Optional: oneof})
	}
	return r
}

func (b *builder) field(f protoreflect.FieldDescriptor) types.Type {
	switch f.Kind() {
	case protoreflect.BoolKind:
		return types.Bool
	case protoreflect.StringKind, protoreflect.BytesKind:
		return types.Str
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return types.Float
	case protoreflect.EnumKind:
		e := &types.Enum{}
		for i := range f.Enum().Values().Len() {
			e.Values = append(e.Values, string(f.Enum().Values().Get(i).Name()))
		}
		return e
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return b.message(f.Message())
	}
	return types.Int
}
