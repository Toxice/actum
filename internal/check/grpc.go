package check

import (
	"net"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/perms"
	"github.com/toxice/ostio-cli/internal/types"
)

// grpc checks what the text of a GRPC step already says, then the body against the request message of the
// .proto file or the cache (design 5.11). It opens no connection. It gives the type of the response.
func (c *checker) grpc(s *ast.Step, pos []ast.Expr, got []types.Type, e env) types.Type {
	protoPath, protoPos := "", s.Pos
	for _, o := range s.Opts {
		if o.Name != "proto" || len(o.Args) != 1 {
			continue
		}
		protoPos = o.Args[0].Value.P()
		str, ok := o.Args[0].Value.(*ast.Str)
		if ok {
			protoPath, ok = literal(str)
		}
		if !ok {
			c.add(protoPos, "type_error", ".proto needs the path written out, not built at run time", `write .proto("./file.proto")`)
			return types.Any
		}
		if err := grpcschema.ProtoPath(protoPath); err != nil {
			c.add(protoPos, err.Code, err.Message, err.Fix)
			return types.Any
		}
	}
	var t grpcschema.Target
	str, ok := pos[0].(*ast.Str)
	if ok {
		var text string
		if text, ok = literal(str); ok {
			var err *errs.Error
			if t, err = grpcschema.ParseTarget(text); err != nil {
				c.add(str.Pos, err.Code, err.Message, err.Fix)
				return types.Any
			}
			c.plaintext(str.Pos, t)
		}
	}
	if !ok {
		c.warn(s.Pos, "grpc_schema_missing", "the target is built at run time, so the body is checked only then", "write the whole address as text")
		return types.Any
	}
	m, found, err := grpcschema.Find(c.p.FileDir(s.Pos.File), protoPath, grpcschema.CacheDir(c.p.Dir), t.Addr, t.Service, t.Method)
	switch {
	case err != nil:
		c.add(protoPos, err.Code, err.Message, err.Fix)
		return types.Any
	case !found:
		scheme := "grpc://"
		if t.TLS {
			scheme = "grpcs://"
		}
		c.warn(s.Pos, "grpc_schema_missing", "there is no schema for "+t.Service+" at "+t.Addr+", so the body is checked only at run time",
			"run: ostio types file.act --grpc "+scheme+t.Addr+`, or add .proto("./file.proto")`)
		return types.Any
	case m.IsStreamingClient():
		c.add(s.Pos, "grpc_error", t.Service+"/"+t.Method+" uses client streaming, which Ostio cannot call", "call a unary or server-streaming method")
		return types.Any
	}
	c.message(pos[1], got[1], m.Input())
	out := grpcschema.MessageType(m.Output())
	if m.IsStreamingServer() {
		return &types.List{Elem: out}
	}
	return out
}

// plaintext refuses grpc:// to another machine unless the block's allow names that very host, as the run does.
func (c *checker) plaintext(pos errs.Pos, t grpcschema.Target) {
	if ip := net.ParseIP(t.Host); t.TLS || t.Host == "localhost" || ip != nil && ip.IsLoopback() || c.lenient || c.act == nil {
		return
	}
	if slices.ContainsFunc(perms.FromAllows(c.act.Allows, "").Net, func(n string) bool { return strings.EqualFold(n, t.Host) }) {
		return
	}
	fix := `use grpcs://, or if plain text is meant add: allow { net = ["` + t.Host + `"] }`
	if c.act.Kind == "hook" { // a hook has no allow
		fix = "use grpcs://"
	}
	c.add(pos, "permission_denied", "grpc:// sends everything in plain text, and "+t.Host+" is another machine", fix)
}

// bare is x without the chain around a literal.
func bare(x ast.Expr) ast.Expr {
	if ch, ok := x.(*ast.Chain); ok && len(ch.Steps) == 0 {
		return ch.Head
	}
	return x
}

// message checks a value meant for a message: x is its expression, got its type.
func (c *checker) message(x ast.Expr, got types.Type, d protoreflect.MessageDescriptor) {
	if c.lenient || grpcschema.WellKnown(d) != nil || d.FullName() == "google.protobuf.Empty" {
		return
	}
	x = bare(x)
	fields := d.Fields()
	// field finds a key under either spelling, amount_cents or amountCents
	field := func(key string, pos errs.Pos) protoreflect.FieldDescriptor {
		if f := fields.ByTextName(key); f != nil {
			return f
		}
		if f := fields.ByJSONName(key); f != nil {
			return f
		}
		var names []string
		for i := range fields.Len() {
			names = append(names, fields.Get(i).TextName())
		}
		c.add(pos, "type_error", string(d.FullName())+" has no field "+key, didYouMean(key, slices.Clone(names), "give only fields of the request message"))
		return nil
	}
	if r, ok := x.(*ast.Record); ok {
		rec, _ := got.(*types.Record)
		given := map[protoreflect.Name]bool{}
		for i, v := range r.Values {
			f := field(r.Keys[i], v.P())
			if f == nil {
				continue
			}
			if given[f.Name()] {
				c.add(v.P(), "type_error", "the field "+f.TextName()+" is given twice", "give it once")
			}
			given[f.Name()] = true
			if rec != nil && i < len(rec.Fields) {
				c.value(v, rec.Fields[i].T, f)
			}
		}
		return
	}
	for _, t := range alternatives(got) {
		switch t := t.(type) {
		case *types.Record:
			for _, tf := range t.Fields {
				if f := field(tf.Name, x.P()); f != nil {
					c.value(x, tf.T, f)
				}
			}
		default:
			if k := class(t); k != "map" && !unknownClass(k) {
				c.add(x.P(), "type_error", "the body is "+t.String()+", but "+string(d.FullName())+" is a record", "give a record of the request's fields")
			}
		}
	}
}

// value checks one field's value. x may be the whole body, when only its type is known.
func (c *checker) value(x ast.Expr, got types.Type, f protoreflect.FieldDescriptor) {
	if got == types.Null { // null leaves a field unset
		return
	}
	x = bare(x)
	what := "the field " + strconv.Quote(f.TextName())
	wrong := func(shape string) {
		c.add(x.P(), "type_error", what+" is "+got.String()+", but it should be "+shape, "give "+shape)
	}
	switch {
	case f.IsMap():
		if r, ok := x.(*ast.Record); ok {
			rec, _ := got.(*types.Record)
			for i, v := range r.Values {
				if rec != nil && i < len(rec.Fields) {
					c.single(v, rec.Fields[i].T, f.MapValue(), what)
				}
			}
		} else if !can(got, "map record") {
			wrong("a record")
		}
	case f.IsList():
		list, isList := present(got).(*types.List)
		if l, ok := x.(*ast.List); ok && isList {
			for _, item := range l.Items {
				c.single(item, list.Elem, f, what)
			}
		} else if !can(got, "list") {
			wrong("a list")
		} else if isList && f.Message() == nil {
			c.single(x, list.Elem, f, what)
		}
	default:
		c.single(x, got, f, what)
	}
}

// single checks a value that is one item of the field's kind.
func (c *checker) single(x ast.Expr, got types.Type, f protoreflect.FieldDescriptor, what string) {
	if got == types.Null {
		return
	}
	x = bare(x)
	var want types.Type
	if md := f.Message(); md == nil {
		want = scalarType(f)
	} else if want = grpcschema.WellKnown(md); want == nil {
		c.message(x, got, md)
		return
	}
	c.expect(x, got, want, what)
}

// scalarType is the type of a field that is no message.
func scalarType(f protoreflect.FieldDescriptor) types.Type {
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
	}
	return types.Int
}
