package interp

import (
	"context"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/perms"
)

func init() { effects["GRPC"] = grpcStep }

// allowNames reports that the block's own allow writes this very host: not inferred, not matched by "*.".
func (f *frame) allowNames(host string) bool {
	return f.act != nil && slices.ContainsFunc(perms.FromAllows(f.act.Allows, "").Net, func(n string) bool { return strings.EqualFold(n, host) })
}

// plaintext refuses grpc:// to another machine unless the action's allow names that very host (design 5.11):
// a host that was only inferred from the text, or matched by "*.", does not turn TLS off.
func (f *frame) plaintext(host string) *errs.Error {
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	if f.testing || f.allowNames(host) {
		return nil
	}
	return errs.New("permission_denied", "grpc:// sends everything in plain text, and "+host+" is another machine",
		f.plaintextFix(host))
}

// plaintextFix says how to reach host: a hook takes no allow, so only TLS is left to it.
func (f *frame) plaintextFix(host string) string {
	if f.act != nil && f.act.Kind == "hook" {
		return "use grpcs://"
	}
	return `use grpcs://, or if plain text is meant add: allow { net = ["` + host + `"] }`
}

// grpcStep calls one gRPC method (design 5.11).
func grpcStep(f *frame, s *ast.Step) (any, *errs.Error) {
	text, err := arg[string](f, s, 0, `the target as "grpcs://host:port/pkg.Service/Method"`)
	if err != nil {
		return nil, err
	}
	t, err := grpcschema.ParseTarget(text)
	if err != nil {
		err.Message = f.short(err.Message, 200)
		return nil, err
	}
	if err := f.allowed(&url.URL{Host: t.Addr}); err != nil {
		return nil, err
	}
	if !t.TLS {
		if err := f.plaintext(t.Host); err != nil {
			return nil, err
		}
	}
	q := host.GRPCRequest{Addr: t.Addr, TLS: t.TLS, Service: t.Service, Method: t.Method, Meta: map[string]string{},
		CacheDir: grpcschema.CacheDir(f.rt.Prog.Dir)}
	if o, ok := f.opt(s, "proto"); ok {
		if q.Proto, err = arg[string](f, o, 0, "the path of a .proto file"); err != nil {
			return nil, err
		}
		q.Dir = f.rt.Prog.FileDir(s.Pos.File)
		if !f.testing && inHub(filepath.Join(q.Dir, q.Proto)) {
			return nil, f.hubClosed("read", q.Proto)
		}
	}
	seen := map[string]bool{}
	for _, o := range s.Opts {
		if o.Name != "header" {
			continue
		}
		name, text, _, err := f.header(o, seen)
		if err != nil {
			return nil, err
		}
		q.Meta[strings.ToLower(name)] = text
	}
	if o, ok := f.opt(s, "auth"); ok { // after header(), as for HTTP
		a, err := f.authorization(o.Args[0].Value)
		if err != nil {
			return nil, err
		}
		q.Meta["authorization"] = a
	}
	if q.Body, err = f.eval(s.Args[1].Value); err != nil {
		return nil, err
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	var out any
	err = f.attempt(s, grpcCall, func(ctx context.Context, _ int) error {
		v, e := h.GRPC(ctx, q)
		out = v
		return e
	})
	if err != nil {
		if err.Code == "grpc_error" || err.Code == "validation_error" {
			c := *err
			c.Message = f.short(c.Message, snippetMax) // the server's own words, which may be long
			return nil, &c
		}
		return nil, err
	}
	return out, nil
}
