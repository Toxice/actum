package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/host"
)

// typesGRPC fetches a service's descriptors by reflection into .ostio/grpc next to the file (or here), and
// prints its methods (design 5.11). With a cache and no --refresh it opens no connection.
func typesGRPC(url, auth string, refresh bool, pos []string, asJSON bool, stdout, stderr io.Writer) int {
	var secrets []string
	fail := func(err error) int {
		var e *errs.Error
		if !errors.As(err, &e) {
			e = errs.New("grpc_error", err.Error(), "check the address, and that the server runs")
		}
		printErrs(stderr, []*errs.Error{e}, scrubber(secrets), asJSON)
		return 1
	}
	t, path, perr := grpcschema.ParseAddr(url)
	if perr != nil || strings.Trim(path, "/") != "" {
		return fail(errs.New("validation_error", "--grpc takes a server address, not "+url, "write grpcs://host:port"))
	}
	dir := "."
	if len(pos) == 1 {
		if _, err := os.Stat(pos[0]); err != nil {
			return fail(errs.New("read_failed", err.Error(), "give the path of your .act file"))
		}
		dir = filepath.Dir(pos[0])
	}
	cache := grpcschema.CacheDir(dir)
	files, cerr := grpcschema.LoadCache(cache, t.Addr)
	if cerr != nil && !refresh {
		return fail(cerr)
	}
	if files == nil || refresh {
		meta := map[string]string{}
		if auth != "" {
			// a token in plain text only ever stays on this machine
			if ip := net.ParseIP(t.Host); !t.TLS && t.Host != "localhost" && (ip == nil || !ip.IsLoopback()) {
				return fail(errs.New("permission_denied", "--auth over grpc:// would send the token to "+t.Host+" in plain text", "use grpcs://"))
			}
			dotenv, err := host.LoadDotEnv(filepath.Join(dir, ".env"))
			if err != nil {
				return fail(asErr(err))
			}
			token, ok := os.LookupEnv(auth)
			if !ok {
				token, ok = dotenv[auth]
			}
			if !ok {
				return fail(errs.New("missing_secret", "the secret "+auth+" is not set", "set "+auth+" in the environment or in .env next to the .act file"))
			}
			secrets = []string{token}
			meta["authorization"] = "Bearer " + token
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		set, err := host.FetchDescriptors(ctx, t.Addr, t.TLS, meta)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				err = errs.New("timeout", "the server did not answer in 60 s", "check the address")
			}
			return fail(err)
		}
		if files, err = grpcschema.Resolve(set); err != nil {
			return fail(errs.New("grpc_error", "the server's descriptors do not fit together: "+err.Error(), "check the server's reflection service"))
		}
		if err := grpcschema.Save(cache, t.Addr, set); err != nil {
			return fail(errs.New("write_failed", err.Error(), "check that the folder is writable"))
		}
	}
	var out strings.Builder
	printMethods(strings.TrimSuffix(url, "/"), files, asJSON, &out)
	text := scrubber(secrets)(out.String())
	if asJSON {
		fmt.Fprint(stdout, text)
		return 0
	}
	for _, ln := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if ln != "" {
			fmt.Fprintln(stdout, ln)
		}
	}
	return 0
}

func printMethods(url string, files *protoregistry.Files, asJSON bool, stdout io.Writer) {
	type method struct {
		Method   string `json:"method"`
		Request  string `json:"request"`
		Response string `json:"response"`
		Note     string `json:"note,omitempty"`
	}
	list := []method{}
	files.RangeFiles(func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			s := f.Services().Get(i)
			for j := range s.Methods().Len() {
				m := s.Methods().Get(j)
				x := method{Method: string(s.FullName()) + "/" + string(m.Name()),
					Request: grpcschema.MessageType(m.Input()).String(), Response: grpcschema.MessageType(m.Output()).String()}
				if m.IsStreamingServer() {
					x.Response = "list<" + x.Response + ">"
				}
				if m.IsStreamingClient() {
					x.Note = "client streaming: Ostio cannot call it"
				}
				list = append(list, x)
			}
		}
		return true
	})
	slices.SortFunc(list, func(a, b method) int { return strings.Compare(a.Method, b.Method) })
	if asJSON {
		b, _ := json.Marshal(list)
		fmt.Fprintln(stdout, string(b))
		return
	}
	for _, m := range list {
		if m.Note != "" {
			fmt.Fprintln(stdout, url+"/"+m.Method+": "+m.Note)
			continue
		}
		fmt.Fprintln(stdout, url+"/"+m.Method+"("+m.Request+") -> "+m.Response)
	}
}
