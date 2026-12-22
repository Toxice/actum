package interp

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/grpcschema"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/perms"
)

func init() { effects["GRPC"] = grpcStep }

// plaintext refuses grpc:// to another machine unless the action's allow names that very host (design 5.11):
// a host that was only inferred from the text, or matched by "*.", does not turn TLS off.
func (f *frame) plaintext(host string) *errs.Error {
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	if f.act != nil {
		for _, n := range perms.FromAllows(f.act.Allows, "").Net {
			if strings.EqualFold(n, host) {
				return nil
			}
		}
	}
	return errs.New("permission_denied", "grpc:// sends everything in plain text, and "+host+" is another machine",
		`use grpcs://, or if plain text is meant add: allow { net = ["`+host+`"] }`)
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
	}
	for _, o := range s.Opts {
		if o.Name != "header" {
			continue
		}
		name, err := arg[string](f, o, 0, "the header name as a str")
		if err != nil {
			return nil, err
		}
		v, err := f.secretValue(o.Args[1].Value)
		if err != nil {
			return nil, err
		}
		if q.Meta[strings.ToLower(name)], err = plain("header "+name, v); err != nil {
			return nil, err
		}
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
