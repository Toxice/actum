// Package grpctest is a local gRPC server with reflection for tests. Its schema is built in Go, so no protoc
// is needed. Only tests import it.
package grpctest

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Service is the one service the server offers.
const Service = "payments.v1.Payments"

type f = descriptorpb.FieldDescriptorProto

func field(name string, n int32, t descriptorpb.FieldDescriptorProto_Type, typeName string) *f {
	out := &f{Name: proto.String(name), Number: proto.Int32(n), Type: t.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()}
	if typeName != "" {
		out.TypeName = proto.String(typeName)
	}
	return out
}

func repeated(x *f) *f {
	x.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	return x
}

func inOneof(x *f) *f {
	x.OneofIndex = proto.Int32(0)
	return x
}

func message(name string, fields ...*f) *descriptorpb.DescriptorProto {
	return &descriptorpb.DescriptorProto{Name: proto.String(name), Field: fields}
}

// File is the schema of payments/v1/payments.proto.
func File() *descriptorpb.FileDescriptorProto {
	const (
		tString = descriptorpb.FieldDescriptorProto_TYPE_STRING
		tInt32  = descriptorpb.FieldDescriptorProto_TYPE_INT32
		tInt64  = descriptorpb.FieldDescriptorProto_TYPE_INT64
		tUint64 = descriptorpb.FieldDescriptorProto_TYPE_UINT64
		tDouble = descriptorpb.FieldDescriptorProto_TYPE_DOUBLE
		tBytes  = descriptorpb.FieldDescriptorProto_TYPE_BYTES
		tEnum   = descriptorpb.FieldDescriptorProto_TYPE_ENUM
		tMsg    = descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	)
	entry := message("CountsEntry", field("key", 1, tString, ""), field("value", 2, tInt64, ""))
	entry.Options = &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)}
	all := message("Everything",
		field("big", 1, tInt64, ""), field("ubig", 2, tUint64, ""), field("raw", 3, tBytes, ""),
		repeated(field("counts", 4, tMsg, ".payments.v1.Everything.CountsEntry")),
		inOneof(field("card", 5, tString, "")), inOneof(field("iban", 6, tString, "")),
		field("at", 7, tMsg, ".google.protobuf.Timestamp"), field("wait", 8, tMsg, ".google.protobuf.Duration"),
		field("maybe", 9, tMsg, ".google.protobuf.Int64Value"), field("extra", 10, tMsg, ".google.protobuf.Struct"),
		field("child", 11, tMsg, ".payments.v1.Everything"), field("status", 12, tEnum, ".payments.v1.Status"),
		field("ratio", 13, tDouble, ""), repeated(field("ids", 14, tInt64, "")), field("small", 15, tInt32, ""),
	)
	all.NestedType = []*descriptorpb.DescriptorProto{entry}
	all.OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("pay_with")}}
	method := func(name, in, out string, client, server bool) *descriptorpb.MethodDescriptorProto {
		return &descriptorpb.MethodDescriptorProto{Name: proto.String(name), InputType: proto.String(".payments.v1." + in),
			OutputType: proto.String(".payments.v1." + out), ClientStreaming: proto.Bool(client), ServerStreaming: proto.Bool(server)}
	}
	return &descriptorpb.FileDescriptorProto{
		Name: proto.String("payments/v1/payments.proto"), Package: proto.String("payments.v1"), Syntax: proto.String("proto3"),
		Dependency: []string{"google/protobuf/duration.proto", "google/protobuf/struct.proto", "google/protobuf/timestamp.proto", "google/protobuf/wrappers.proto"},
		EnumType: []*descriptorpb.EnumDescriptorProto{{Name: proto.String("Status"), Value: []*descriptorpb.EnumValueDescriptorProto{
			{Name: proto.String("OPEN"), Number: proto.Int32(0)}, {Name: proto.String("PAID"), Number: proto.Int32(1)}, {Name: proto.String("VOID"), Number: proto.Int32(2)},
		}}},
		MessageType: []*descriptorpb.DescriptorProto{
			message("GetInvoiceRequest", field("id", 1, tString, ""), field("amount_cents", 2, tInt64, "")),
			message("Invoice", field("id", 1, tString, ""), field("amount_cents", 2, tInt64, ""), field("status", 3, tEnum, ".payments.v1.Status"), field("customer", 4, tString, "")),
			all,
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Payments"), Method: []*descriptorpb.MethodDescriptorProto{
			method("GetInvoice", "GetInvoiceRequest", "Invoice", false, false),
			method("ListInvoices", "GetInvoiceRequest", "Invoice", false, true),
			method("Upload", "Invoice", "Invoice", true, false),
			method("Echo", "Everything", "Everything", false, false),
		}}},
	}
}

var _ = []any{durationpb.File_google_protobuf_duration_proto, structpb.File_google_protobuf_struct_proto,
	timestamppb.File_google_protobuf_timestamp_proto, wrapperspb.File_google_protobuf_wrappers_proto}

// Set is File with everything it imports.
func Set() *descriptorpb.FileDescriptorSet {
	set := &descriptorpb.FileDescriptorSet{}
	own := File()
	for _, dep := range own.Dependency {
		d, err := protoregistry.GlobalFiles.FindFileByPath(dep)
		if err != nil {
			panic(err)
		}
		set.File = append(set.File, protodesc.ToFileDescriptorProto(d))
	}
	set.File = append(set.File, own)
	return set
}

// Files is Set, resolved.
func Files() *protoregistry.Files {
	files, err := protodesc.NewFiles(Set())
	if err != nil {
		panic(err)
	}
	return files
}

// Message makes a message of the schema from its JSON form.
func Message(name, js string) proto.Message {
	d, err := Files().FindDescriptorByName(protoreflect.FullName("payments.v1." + name))
	if err != nil {
		panic(err)
	}
	m := dynamicpb.NewMessage(d.(protoreflect.MessageDescriptor))
	if err := protojson.Unmarshal([]byte(js), m); err != nil {
		panic(err)
	}
	return m
}

// Call is one request the server received.
type Call struct {
	Method string
	Meta   metadata.MD
	Body   string // the request as JSON
}

// Handler answers one call: send each response, or return a status error.
type Handler func(ctx context.Context, method, body string, send func(proto.Message) error) error

// Server is a running test server.
type Server struct {
	Addr string

	mu      sync.Mutex
	calls   []Call
	streams int // reflection streams opened
	auth    string
	s       *grpc.Server
}

// Options changes how the server behaves.
type Options struct {
	Alpha  bool // offer only grpc.reflection.v1alpha
	NoRefl bool
	Handle Handler
}

type services struct{}

func (services) GetServiceInfo() map[string]grpc.ServiceInfo {
	return map[string]grpc.ServiceInfo{Service: {}}
}

// Calls lists the requests so far, reflection not included.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// Reflections counts the reflection streams opened.
func (s *Server) Reflections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

// ReflectionAuth is the authorization header of the last reflection stream.
func (s *Server) ReflectionAuth() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.auth
}

// Stop closes the server at once.
func (s *Server) Stop() { s.s.Stop() }

// Start serves on loopback until the test ends.
func Start(t testing.TB, o Options) *Server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	out := &Server{Addr: l.Addr().String()}
	files := Files()
	handle := o.Handle
	if handle == nil {
		handle = Invoices
	}
	out.s = grpc.NewServer(
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
			if info.FullMethod == "/grpc.reflection.v1.ServerReflection/ServerReflectionInfo" || info.FullMethod == "/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo" {
				out.mu.Lock()
				out.streams++
				md, _ := metadata.FromIncomingContext(ss.Context())
				out.auth = strings.Join(md.Get("authorization"), ",")
				out.mu.Unlock()
			}
			return next(srv, ss)
		}),
		grpc.UnknownServiceHandler(func(_ any, ss grpc.ServerStream) error {
			full, _ := grpc.MethodFromServerStream(ss)
			d, err := files.FindDescriptorByName(Service)
			if err != nil {
				return err
			}
			var m protoreflect.MethodDescriptor
			ms := d.(protoreflect.ServiceDescriptor).Methods()
			for i := range ms.Len() {
				if full == "/"+Service+"/"+string(ms.Get(i).Name()) {
					m = ms.Get(i)
				}
			}
			if m == nil {
				return status.Error(codes.Unimplemented, "no such method")
			}
			in := dynamicpb.NewMessage(m.Input())
			if err := ss.RecvMsg(in); err != nil {
				return err
			}
			b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(in)
			if err != nil {
				return err
			}
			md, _ := metadata.FromIncomingContext(ss.Context())
			out.mu.Lock()
			out.calls = append(out.calls, Call{Method: string(m.Name()), Meta: md, Body: string(b)})
			out.mu.Unlock()
			return handle(ss.Context(), string(m.Name()), string(b), func(msg proto.Message) error { return ss.SendMsg(msg) })
		}),
	)
	opts := reflection.ServerOptions{Services: services{}, DescriptorResolver: files}
	switch {
	case o.NoRefl:
	case o.Alpha:
		registerAlpha(out.s, opts)
	default:
		registerV1(out.s, opts)
	}
	go out.s.Serve(l)
	t.Cleanup(out.s.Stop)
	return out
}

// Invoices is the handler used when none is given.
func Invoices(_ context.Context, method, body string, send func(proto.Message) error) error {
	switch method {
	case "Echo":
		return send(Message("Everything", body))
	case "ListInvoices":
		for _, id := range []string{"inv_1", "inv_2"} {
			if err := send(Message("Invoice", `{"id":"`+id+`","amount_cents":"9007199254740993","status":"PAID"}`)); err != nil {
				return err
			}
		}
		return nil
	}
	return send(Message("Invoice", `{"id":"inv_1","amount_cents":"9007199254740993","customer":"c9"}`))
}
