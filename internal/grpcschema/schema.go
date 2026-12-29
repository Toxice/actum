package grpcschema

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
)

// maxSchema bounds a cache file.
const maxSchema = 10 << 20

// CacheDir is where the program in dir keeps what `ostio types --grpc` fetched.
func CacheDir(dir string) string { return filepath.Join(disk.DataDir(dir), "grpc") }

// cacheFile is <host>_<port>.binpb; the colons of an IPv6 address are not allowed in a Windows file name.
func cacheFile(dir, addr string) string {
	name := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		name = strings.Trim(addr[:i], "[]") + "_" + addr[i+1:]
	}
	return filepath.Join(dir, strings.ReplaceAll(name, ":", "-")+".binpb")
}

// Resolve links a descriptor set. A broken one (a missing import, a cycle) is an error, never a panic.
func Resolve(set *descriptorpb.FileDescriptorSet) (files *protoregistry.Files, err error) {
	defer func() {
		if r := recover(); r != nil {
			files, err = nil, errors.New("the descriptors are broken")
		}
	}()
	return protodesc.NewFiles(set)
}

// LoadCache reads the cached schema of addr; nil with no error means there is none.
func LoadCache(dir, addr string) (*protoregistry.Files, *errs.Error) {
	path := cacheFile(dir, addr)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var b []byte
	if err == nil {
		defer f.Close()
		b, err = io.ReadAll(io.LimitReader(f, maxSchema+1))
	}
	set := &descriptorpb.FileDescriptorSet{}
	if err == nil && len(b) > maxSchema {
		err = errors.New("it is larger than 10 MB")
	}
	if err == nil {
		err = proto.Unmarshal(b, set)
	}
	var files *protoregistry.Files
	if err == nil {
		files, err = Resolve(set)
	}
	if err != nil {
		return nil, errs.New("grpc_error", "the schema cache "+path+" cannot be read: "+strings.TrimPrefix(err.Error(), "proto:"), refresh(addr))
	}
	return files, nil
}

func refresh(addr string) string {
	return "run: ostio types file.act --grpc grpcs://" + addr + " --refresh (grpc:// for plain text)"
}

// Save writes the cached schema of addr. It holds descriptors only.
func Save(dir, addr string, set *descriptorpb.FileDescriptorSet) error {
	b, err := proto.Marshal(set)
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // nothing left after the rename
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), cacheFile(dir, addr))
}

// Source gives the files that describe service: the .proto file under protoDir when one is named, else the
// cache. nil with no error means neither has it.
func Source(protoDir, protoPath, cacheDir, addr, service string) (*protoregistry.Files, *errs.Error) {
	var files *protoregistry.Files
	var err *errs.Error
	if protoPath != "" {
		files, err = LoadProto(protoDir, protoPath)
	} else {
		files, err = LoadCache(cacheDir, addr)
	}
	if err != nil || files == nil {
		return nil, err
	}
	if d, ferr := files.FindDescriptorByName(protoreflect.FullName(service)); ferr == nil {
		if _, ok := d.(protoreflect.ServiceDescriptor); ok {
			return files, nil
		}
	}
	if protoPath != "" {
		return nil, errs.New("grpc_error", protoPath+" has no service "+service, "check the package and the service name in the address, and the .proto file")
	}
	return nil, nil
}

// Method finds service/method in files that have the service. fix says what to do when the method is not there.
func Method(files *protoregistry.Files, service, method, fix string) (protoreflect.MethodDescriptor, *errs.Error) {
	d, err := files.FindDescriptorByName(protoreflect.FullName(service))
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if err != nil || !ok {
		return nil, errs.New("grpc_error", "the schema has no service "+service, fix)
	}
	if m := sd.Methods().ByName(protoreflect.Name(method)); m != nil {
		return m, nil
	}
	var names []string
	for i := range sd.Methods().Len() {
		names = append(names, string(sd.Methods().Get(i).Name()))
	}
	return nil, errs.New("grpc_error", service+" has no method "+method, "its methods are: "+strings.Join(names, ", ")+"; "+fix)
}

// Find is the method as `ostio check` knows it, with no network. false means there is no source for it.
func Find(protoDir, protoPath, cacheDir, addr, service, method string) (protoreflect.MethodDescriptor, bool, *errs.Error) {
	files, err := Source(protoDir, protoPath, cacheDir, addr, service)
	if err != nil || files == nil {
		return nil, false, err
	}
	fix := refresh(addr)
	if protoPath != "" {
		fix = "check the method name in " + protoPath
	}
	m, err := Method(files, service, method, fix)
	return m, err == nil, err
}
