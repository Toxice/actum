package grpcschema

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protocompile/protoutil"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/toxice/actum/internal/errs"
)

// Limits of the .proto files of one schema. Deep nesting costs memory out of all proportion to the file.
const (
	maxProtoFile  = 1 << 20
	maxProtoFiles = 200
	maxNesting    = 200
)

const protoFix = `write .proto("./file.proto"): a .proto file in the .act file's folder or below, with imports below its own folder`

// ProtoPath refuses what .proto(...) may not name: only a .proto file under the .act file's folder.
func ProtoPath(p string) *errs.Error {
	if path.Ext(p) != ".proto" || !filepath.IsLocal(filepath.FromSlash(p)) {
		return errs.New("validation_error", ".proto cannot read "+p, protoFix)
	}
	return nil
}

// depth is how far braces and brackets nest; comments and strings are counted too, which only overstates it.
func depth(b []byte) int {
	n, most := 0, 0
	for _, c := range b {
		switch c {
		case '{', '[', '(', '<':
			n++
			most = max(most, n)
		case '}', ']', ')', '>':
			n = max(n-1, 0)
		}
	}
	return most
}

// LoadProto compiles the .proto file at name under dir. Imports are read from its folder, never outside it
// (os.Root also stops a link that leads out); google/protobuf/*.proto are bundled.
func LoadProto(dir, name string) (files *protoregistry.Files, out *errs.Error) {
	if err := ProtoPath(name); err != nil {
		return nil, err
	}
	fail := func(err error) (*protoregistry.Files, *errs.Error) {
		return nil, errs.New("grpc_error", "cannot read the schema in "+name+": "+err.Error(), protoFix)
	}
	defer func() {
		if r := recover(); r != nil {
			files, out = fail(errors.New("the compiler failed on it"))
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	sub, base := path.Split(path.Clean(filepath.ToSlash(name)))

	var mu sync.Mutex
	count := 0
	open := func(imp string) (io.ReadCloser, error) {
		if !filepath.IsLocal(filepath.FromSlash(imp)) {
			return nil, fs.ErrNotExist
		}
		f, err := root.Open(path.Join(sub, imp))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxProtoFile+1))
		if err != nil {
			return nil, err
		}
		mu.Lock()
		count++
		n := count
		mu.Unlock()
		switch {
		case len(b) > maxProtoFile:
			return nil, errors.New(imp + " is larger than 1 MB")
		case n > maxProtoFiles:
			return nil, errors.New("more than 200 files are imported")
		case depth(b) > maxNesting:
			return nil, errors.New(imp + " nests too deeply")
		}
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	c := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{Accessor: open})}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	compiled, err := c.Compile(ctx, base)
	if err != nil {
		return fail(err)
	}
	// rebuilt from the plain descriptors, the same form reflection and the cache give
	set := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	var add func(f protoreflect.FileDescriptor)
	add = func(f protoreflect.FileDescriptor) {
		if seen[f.Path()] {
			return
		}
		seen[f.Path()] = true
		for i := range f.Imports().Len() {
			add(f.Imports().Get(i).FileDescriptor)
		}
		set.File = append(set.File, protoutil.ProtoFromFileDescriptor(f))
	}
	for _, f := range compiled {
		add(f)
	}
	if files, err = Resolve(set); err != nil {
		return fail(err)
	}
	return files, nil
}
