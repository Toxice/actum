package host

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/value"
)

// GRPCRequest is one unary or server-streaming call. Meta names are lower-case. Proto is a .proto path under
// Dir, or empty; CacheDir holds what `ostio types --grpc` fetched.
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

// maxGRPCConns bounds the connections a host keeps: an address can be built at run time.
const maxGRPCConns = 64

type grpcConn struct {
	cc *grpc.ClientConn

	// guarded by Real.grpcMu
	uses   int    // calls using it now
	last   uint64 // when it was last taken or given back; the smallest is the oldest
	worked bool   // it has reached its server at least once

	mu sync.Mutex
	// reflected descriptors by service; shortcut: kept until the process ends, so a redeployed server with a
	// new schema needs a restart of serve.
	files map[string]*protoregistry.Files // keyed by service, and by service and .proto file
}

// conn gives the one connection to addr, and the func that gives it back. NewClient does not connect until
// the first call.
func (r *Real) conn(addr string, secure bool) (*grpcConn, func(), error) {
	key := strconv.FormatBool(secure) + " " + addr
	r.grpcMu.Lock()
	defer r.grpcMu.Unlock()
	c := r.grpcConns[key]
	if c == nil {
		cc, err := Dial(addr, secure)
		if err != nil {
			return nil, nil, err
		}
		if r.grpcConns == nil {
			r.grpcConns = map[string]*grpcConn{}
		}
		r.trimGRPC(maxGRPCConns - 1)
		c = &grpcConn{cc: cc, files: map[string]*protoregistry.Files{}}
		r.grpcConns[key] = c
	}
	c.uses++
	r.grpcSeq++
	c.last = r.grpcSeq
	return c, func() { r.release(key, c) }, nil
}

// release gives a connection back. One that never reached its server is not kept.
func (r *Real) release(key string, c *grpcConn) {
	r.grpcMu.Lock()
	defer r.grpcMu.Unlock()
	c.uses--
	r.grpcSeq++
	c.last = r.grpcSeq
	c.worked = c.worked || c.cc.GetState() == connectivity.Ready
	if c.uses == 0 && !c.worked && r.grpcConns[key] == c {
		delete(r.grpcConns, key)
		c.cc.Close()
	}
	r.trimGRPC(maxGRPCConns)
}

// trimGRPC closes idle connections, the oldest first, until at most keep are left. Those in use stay, so
// more than maxGRPCConns calls at once have more for as long as they run. Call it under grpcMu.
func (r *Real) trimGRPC(keep int) {
	for len(r.grpcConns) > keep {
		oldest := ""
		for k, c := range r.grpcConns {
			if c.uses == 0 && (oldest == "" || c.last < r.grpcConns[oldest].last) {
				oldest = k
			}
		}
		if oldest == "" {
			return
		}
		r.grpcConns[oldest].cc.Close()
		delete(r.grpcConns, oldest)
	}
}

// Dial makes a connection with the limits of every Ostio call. The address is dialled as written: no DNS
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
	// gRPC reads the clock against the deadline and can report it before Go's timer has ended ctx; the timer is due, so wait for it
	if d, ok := ctx.Deadline(); ok && !d.After(time.Now()) {
		<-ctx.Done()
	}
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
	c, done, err := r.conn(q.Addr, q.TLS)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithCancel(withMeta(ctx, q.Meta)) // ending the call frees its stream
	defer cancel()
	files, method, err := c.find(ctx, q)
	if err != nil {
		return nil, grpcError(ctx, "the schema of "+what, err)
	}
	types, in, err := requestMessage(files, method, q)
	if err != nil {
		return nil, err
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

// requestMessage is q's body as the request of method, or why it cannot be sent. A mocked call asks the same
// (CheckGRPC), so a test cannot pass on a request that the real call refuses.
func requestMessage(files *protoregistry.Files, method protoreflect.MethodDescriptor, q GRPCRequest) (*dynamicpb.Types, *dynamicpb.Message, error) {
	what := q.Service + "/" + q.Method
	if method.IsStreamingClient() {
		return nil, nil, errs.New("grpc_error", what+" uses client streaming, which Ostio cannot call", "call a unary or server-streaming method")
	}
	types := dynamicpb.NewTypes(files)
	in := dynamicpb.NewMessage(method.Input())
	if q.Body != nil {
		b, err := value.Marshal(q.Body)
		if errors.Is(err, value.ErrTooLarge) {
			return nil, nil, tooLarge("the request of " + what)
		}
		if err == nil {
			err = protojson.UnmarshalOptions{Resolver: types}.Unmarshal(b, in)
		}
		if err != nil {
			return nil, nil, errs.New("validation_error", "the body does not fit "+string(method.Input().FullName())+": "+strings.TrimPrefix(err.Error(), "proto:"),
				"give only the fields of the request message, with values of their types")
		}
	}
	if proto.Size(in) > MaxBody {
		return nil, nil, tooLarge("the request of " + what)
	}
	return types, in, nil
}

// CheckGRPC checks q against its .proto file or the cache, without a connection. With neither there is
// nothing to check.
func CheckGRPC(q GRPCRequest) error {
	files, serr := grpcschema.Source(q.Dir, q.Proto, q.CacheDir, q.Addr, q.Service)
	if serr != nil {
		return serr
	}
	if files == nil {
		return nil
	}
	m, serr := grpcschema.Method(files, q.Service, q.Method, "check the method name in the address")
	if serr != nil {
		return serr
	}
	_, _, err := requestMessage(files, m, q)
	return err
}

// find gives the method's descriptor and the files it came from: the .proto file, else the cache, else
// reflection (design 5.11).
func (c *grpcConn) find(ctx context.Context, q GRPCRequest) (*protoregistry.Files, protoreflect.MethodDescriptor, error) {
	key := q.Service
	if q.Proto != "" {
		key += " " + filepath.Join(q.Dir, q.Proto)
	}
	c.mu.Lock()
	files := c.files[key]
	c.mu.Unlock()
	if files == nil {
		var serr *errs.Error
		if files, serr = grpcschema.Source(q.Dir, q.Proto, q.CacheDir, q.Addr, q.Service); serr != nil {
			return nil, nil, serr
		}
		if files == nil {
			var err error
			if files, err = reflectService(ctx, c.cc, q.Service); err != nil {
				return nil, nil, err
			}
		}
		c.mu.Lock()
		c.files[key] = files
		c.mu.Unlock()
	}
	m, err := grpcschema.Method(files, q.Service, q.Method, "check the method name in the address")
	if err != nil {
		return nil, nil, err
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
