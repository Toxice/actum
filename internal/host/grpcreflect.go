package host

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	v1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	alpha "google.golang.org/grpc/reflection/grpc_reflection_v1alpha"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
)

// maxFiles bounds what one server can make us read.
const maxFiles = 1000

// reflector is one open reflection stream. The two versions have the same wire shape.
type reflector struct {
	stream grpc.ClientStream
	alpha  bool
}

// ask sends one request and returns the answer in the v1 form.
func (r reflector) ask(req *v1.ServerReflectionRequest) (*v1.ServerReflectionResponse, error) {
	var send proto.Message = req
	if r.alpha {
		a := &alpha.ServerReflectionRequest{}
		if err := convert(req, a); err != nil {
			return nil, err
		}
		send = a
	}
	if err := r.stream.SendMsg(send); err != nil && !errors.Is(err, io.EOF) { // EOF: the status comes from RecvMsg
		return nil, err
	}
	out := &v1.ServerReflectionResponse{}
	if !r.alpha {
		return out, r.stream.RecvMsg(out)
	}
	a := &alpha.ServerReflectionResponse{}
	if err := r.stream.RecvMsg(a); err != nil {
		return nil, err
	}
	return out, convert(a, out)
}

func convert(from, to proto.Message) error {
	b, err := proto.Marshal(from)
	if err != nil {
		return err
	}
	return proto.Unmarshal(b, to)
}

// withReflection runs f on a reflection stream, v1 first and v1alpha when the server has no v1.
func withReflection(ctx context.Context, cc *grpc.ClientConn, f func(reflector) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var err error
	for i, path := range []string{"/grpc.reflection.v1.ServerReflection/ServerReflectionInfo", "/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo"} {
		var s grpc.ClientStream
		if s, err = cc.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true, ClientStreams: true}, path); err != nil {
			return err
		}
		if err = f(reflector{stream: s, alpha: i == 1}); status.Code(err) != codes.Unimplemented {
			return err
		}
	}
	return errs.New("grpc_error", "the server offers no gRPC reflection, so its schema is unknown",
		`turn reflection on in the server, or give the schema with .proto("./file.proto")`)
}

// descriptors collects a symbol's files and everything they import.
type descriptors struct {
	r     reflector
	files map[string]*descriptorpb.FileDescriptorProto
	size  int
}

func (d *descriptors) fetch(req *v1.ServerReflectionRequest) error {
	res, err := d.r.ask(req)
	if err != nil {
		return err
	}
	if e := res.GetErrorResponse(); e != nil {
		if codes.Code(e.ErrorCode) == codes.Unimplemented {
			return status.Error(codes.Unimplemented, e.ErrorMessage)
		}
		what := req.GetFileContainingSymbol() + req.GetFileByFilename()
		return errs.New("grpc_error", "reflection cannot give "+what+": "+e.ErrorMessage, "check the package and the service name in the address")
	}
	for _, raw := range res.GetFileDescriptorResponse().GetFileDescriptorProto() {
		fd := &descriptorpb.FileDescriptorProto{}
		if err := proto.Unmarshal(raw, fd); err != nil {
			return errs.New("grpc_error", "reflection sent a descriptor that cannot be read", "check the server's reflection service")
		}
		if d.size += len(raw); d.size > MaxBody || len(d.files) >= maxFiles {
			return tooLarge("the schema")
		}
		d.files[fd.GetName()] = fd
	}
	return nil
}

// imports fetches what the files so far import. A well-known type the server does not send is ours.
func (d *descriptors) imports() error {
	asked := map[string]bool{}
	for {
		var missing []string
		for _, f := range d.files {
			for _, dep := range f.Dependency {
				if d.files[dep] == nil && !asked[dep] {
					missing = append(missing, dep)
				}
			}
		}
		if len(missing) == 0 {
			return nil
		}
		slices.Sort(missing)
		for _, name := range slices.Compact(missing) {
			asked[name] = true
			if d.files[name] != nil {
				continue
			}
			if known, err := protoregistry.GlobalFiles.FindFileByPath(name); err == nil {
				d.files[name] = protodesc.ToFileDescriptorProto(known)
				continue
			}
			if err := d.fetch(&v1.ServerReflectionRequest{MessageRequest: &v1.ServerReflectionRequest_FileByFilename{FileByFilename: name}}); err != nil {
				return err
			}
		}
	}
}

func (d *descriptors) set() *descriptorpb.FileDescriptorSet {
	set := &descriptorpb.FileDescriptorSet{}
	names := make([]string, 0, len(d.files))
	for n := range d.files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		set.File = append(set.File, d.files[n])
	}
	return set
}

func (d *descriptors) symbol(name string) error {
	if err := d.fetch(&v1.ServerReflectionRequest{MessageRequest: &v1.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: name}}); err != nil {
		return err
	}
	return d.imports()
}

func reflectService(ctx context.Context, cc *grpc.ClientConn, service string) (*protoregistry.Files, error) {
	var d *descriptors
	err := withReflection(ctx, cc, func(r reflector) error {
		d = &descriptors{r: r, files: map[string]*descriptorpb.FileDescriptorProto{}}
		return d.symbol(service)
	})
	if err != nil {
		return nil, err
	}
	files, err := grpcschema.Resolve(d.set())
	if err != nil {
		return nil, errs.New("grpc_error", "the server's descriptors do not fit together: "+err.Error(), "check the server's reflection service")
	}
	return files, nil
}

// FetchDescriptors reads the schema of every service at addr, for `ostio types --grpc`.
func FetchDescriptors(ctx context.Context, addr string, secure bool, meta map[string]string) (*descriptorpb.FileDescriptorSet, error) {
	cc, err := Dial(addr, secure)
	if err != nil {
		return nil, err
	}
	defer cc.Close()
	ctx = withMeta(ctx, meta)
	var d *descriptors
	err = withReflection(ctx, cc, func(r reflector) error {
		d = &descriptors{r: r, files: map[string]*descriptorpb.FileDescriptorProto{}}
		res, err := r.ask(&v1.ServerReflectionRequest{MessageRequest: &v1.ServerReflectionRequest_ListServices{}})
		if err != nil {
			return err
		}
		if e := res.GetErrorResponse(); e != nil {
			return status.Error(codes.Code(e.ErrorCode), e.ErrorMessage)
		}
		services := res.GetListServicesResponse().GetService()
		if len(services) > maxFiles {
			return tooLarge("the list of services")
		}
		for _, s := range services {
			if strings.HasPrefix(s.Name, "grpc.reflection.") {
				continue
			}
			if err := d.symbol(s.Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, grpcError(ctx, "the schema of "+addr, err)
	}
	return d.set(), nil
}
