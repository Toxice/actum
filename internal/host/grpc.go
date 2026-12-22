package host

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

// GRPCRequest is one unary or server-streaming call. Meta names are lower-case. Proto is a .proto path under
// Dir, or empty; CacheDir holds what `actum types --grpc` fetched.
type GRPCRequest struct {
	Addr            string
	TLS             bool
	Service, Method string
	Body            any
	Meta            map[string]string
	Dir, Proto      string
	CacheDir        string
}

// streamItemMin is what one streamed message counts at least, so endless empty messages still reach MaxBody.
const streamItemMin = 100

type grpcConn struct {
	cc *grpc.ClientConn

	mu sync.Mutex
	// reflected descriptors by service; shortcut: kept until the process ends, so a redeployed server with a
	// new schema needs a restart of serve.
	files map[string]*protoregistry.Files
}

// conn gives the one connection to addr. NewClient does not connect until the first call.
func (r *Real) conn(addr string, secure bool) (*grpcConn, error) {
	key := strconv.FormatBool(secure) + " " + addr
	r.grpcMu.Lock()
	defer r.grpcMu.Unlock()
	if c := r.grpcConns[key]; c != nil {
		return c, nil
	}
	cc, err := Dial(addr, secure)
	if err != nil {
		return nil, err
	}
	if r.grpcConns == nil {
		r.grpcConns = map[string]*grpcConn{}
	}
	c := &grpcConn{cc: cc, files: map[string]*protoregistry.Files{}}
	r.grpcConns[key] = c
	return c, nil
}

// Dial makes a connection with the limits of every Actum call. The address is dialled as written: no DNS
// service config, and no retries of grpc's own.
func Dial(addr string, secure bool) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if secure {
		creds = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	cc, err := grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(creds),
		grpc.WithDisableServiceConfig(), grpc.WithDisableRetry(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxBody), grpc.MaxCallSendMsgSize(MaxBody)))
	if err != nil {
		return nil, errs.New("grpc_error", "cannot use the gRPC address "+addr+": "+err.Error(), "check the host and the port")
	}
	return cc, nil
}

var statusNames = [...]string{"OK", "CANCELLED", "UNKNOWN", "INVALID_ARGUMENT", "DEADLINE_EXCEEDED", "NOT_FOUND", "ALREADY_EXISTS",
	"PERMISSION_DENIED", "RESOURCE_EXHAUSTED", "FAILED_PRECONDITION", "ABORTED", "OUT_OF_RANGE", "UNIMPLEMENTED", "INTERNAL", "UNAVAILABLE",
	"DATA_LOSS", "UNAUTHENTICATED"}

// grpcError turns what a call returned into the context's error or an error record. what names the call.
func grpcError(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var own *errs.Error
	if errors.As(err, &own) {
		return own
	}
	st := status.Convert(err)
	code := st.Code()
	if code == codes.ResourceExhausted && strings.Contains(st.Message(), "larger than max") {
		return tooLarge("a message of " + what)
	}
	name := "UNKNOWN"
	if int(code) < len(statusNames) {
		name = statusNames[code]
	}
	fix := "check the request, the address and the service's own logs"
	switch code {
	case codes.Unauthenticated, codes.PermissionDenied:
		fix = "check that the token is set and valid: add .auth(NAME) to the step"
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
		fix = "the service is busy or cannot be reached; check the address and grpc:// or grpcs://, or add .retry(n, safe)"
	}
	e := errs.New("grpc_error", what+" returned "+name+": "+st.Message(), fix)
	e.Retryable = code == codes.Unavailable || code == codes.DeadlineExceeded || code == codes.ResourceExhausted
	return e
}

func withMeta(ctx context.Context, meta map[string]string) context.Context {
	if len(meta) == 0 {
		return ctx
	}
	return metadata.NewOutgoingContext(ctx, metadata.New(meta))
}

func (r *Real) GRPC(ctx context.Context, q GRPCRequest) (any, error) {
	what := q.Service + "/" + q.Method
	c, err := r.conn(q.Addr, q.TLS)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(withMeta(ctx, q.Meta)) // ending the call frees its stream
	defer cancel()
	files, method, err := c.find(ctx, q)
	if err != nil {
		return nil, grpcError(ctx, "the schema of "+what, err)
	}
	if method.IsStreamingClient() {
		return nil, errs.New("grpc_error", what+" uses client streaming, which Actum cannot call", "call a unary or server-streaming method")
	}
	types := dynamicpb.NewTypes(files)
	in := dynamicpb.NewMessage(method.Input())
	if q.Body != nil {
		b, err := value.Marshal(q.Body)
		if errors.Is(err, value.ErrTooLarge) {
			return nil, tooLarge("the request of " + what)
		}
		if err == nil {
			err = protojson.UnmarshalOptions{Resolver: types}.Unmarshal(b, in)
		}
		if err != nil {
			return nil, errs.New("validation_error", "the body does not fit "+string(method.Input().FullName())+": "+strings.TrimPrefix(err.Error(), "proto:"),
				"give only the fields of the request message, with values of their types")
		}
	}
	if proto.Size(in) > MaxBody {
		return nil, tooLarge("the request of " + what)
	}

	// decode is one response as a value, and how long its JSON is
	decode := func(m proto.Message) (any, int, error) {
		b, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true, Resolver: types}.Marshal(m)
		if err == nil {
			var v any
			if v, err = value.Unmarshal(b); err == nil {
				return fromJSON(method.Output(), v), len(b), nil
			}
		}
		return nil, 0, errs.New("grpc_error", "cannot read the response of "+what+": "+strings.TrimPrefix(err.Error(), "proto:"),
			"check the schema; an Any field needs its type in the same files")
	}
	path := "/" + q.Service + "/" + q.Method
	if !method.IsStreamingServer() {
		out := dynamicpb.NewMessage(method.Output())
		if err := c.cc.Invoke(ctx, path, in, out); err != nil {
			return nil, grpcError(ctx, what, err)
		}
		v, _, err := decode(out)
		return v, err
	}
	s, err := c.cc.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, path)
	if err == nil {
		if err = s.SendMsg(in); err == nil {
			err = s.CloseSend()
		}
	}
	if err != nil && !errors.Is(err, io.EOF) { // EOF: the status comes from RecvMsg
		return nil, grpcError(ctx, what, err)
	}
	list, total := []any{}, 0
	for {
		out := dynamicpb.NewMessage(method.Output())
		if err := s.RecvMsg(out); errors.Is(err, io.EOF) {
			return list, nil
		} else if err != nil {
			return nil, grpcError(ctx, what, err)
		}
		v, n, err := decode(out)
		if err != nil {
			return nil, err
		}
		if total += max(n, streamItemMin); total > MaxBody {
			return nil, tooLarge("the stream of " + what)
		}
		list = append(list, v)
	}
}

// find gives the method's descriptor, and the files it came from.
func (c *grpcConn) find(ctx context.Context, q GRPCRequest) (*protoregistry.Files, protoreflect.MethodDescriptor, error) {
	c.mu.Lock()
	files := c.files[q.Service]
	c.mu.Unlock()
	if files == nil {
		var err error
		if files, err = reflectService(ctx, c.cc, q.Service); err != nil {
			return nil, nil, err
		}
		c.mu.Lock()
		c.files[q.Service] = files
		c.mu.Unlock()
	}
	d, err := files.FindDescriptorByName(protoreflect.FullName(q.Service))
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if err != nil || !ok {
		return nil, nil, errs.New("grpc_error", "the schema has no service "+q.Service, "check the package and the service name in the address")
	}
	m := sd.Methods().ByName(protoreflect.Name(q.Method))
	if m == nil {
		var names []string
		for i := range sd.Methods().Len() {
			names = append(names, string(sd.Methods().Get(i).Name()))
		}
		return nil, nil, errs.New("grpc_error", q.Service+" has no method "+q.Method, "its methods are: "+strings.Join(names, ", "))
	}
	return files, m, nil
}

func (r *Real) closeGRPC() {
	r.grpcMu.Lock()
	conns := r.grpcConns
	r.grpcConns = nil
	r.grpcMu.Unlock()
	for _, c := range conns {
		c.cc.Close()
	}
}
