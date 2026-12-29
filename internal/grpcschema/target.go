// Package grpcschema knows how a gRPC call is written and where its schema comes from (design 5.11).
package grpcschema

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/toxice/ostio-cli/internal/errs"
)

// Target is one grpc[s]://host:port/pkg.Service/Method. Host and Addr are lower-case.
type Target struct {
	Addr, Host, Service, Method string
	TLS                         bool
}

const targetFix = `write it as "grpcs://host:port/package.Service/Method"`

// hostPat is a name, an IPv4 or an IPv6 address; the cache file is named after it.
var hostPat = regexp.MustCompile(`^[a-z0-9_]([a-z0-9._-]*[a-z0-9_.])?$|^[0-9a-f:.]*:[0-9a-f:.]*$`)

// ParseAddr reads grpc[s]://host:port; the rest of the URL is given back.
func ParseAddr(s string) (t Target, path string, err *errs.Error) {
	bad := errs.New("validation_error", "not a gRPC address: "+strconv.Quote(s), targetFix)
	u, perr := url.Parse(s)
	if perr != nil || (u.Scheme != "grpc" && u.Scheme != "grpcs") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return t, "", bad
	}
	t.Host = strings.ToLower(u.Hostname())
	port, perr := strconv.Atoi(u.Port())
	if perr != nil || port < 1 || port > 65535 || !hostPat.MatchString(t.Host) {
		return t, "", bad
	}
	t.TLS, t.Addr = u.Scheme == "grpcs", net.JoinHostPort(t.Host, strconv.Itoa(port))
	return t, u.Path, nil
}

// ParseTarget reads the first argument of a GRPC step.
func ParseTarget(s string) (Target, *errs.Error) {
	t, path, err := ParseAddr(s)
	if err == nil {
		parts := strings.Split(path, "/")
		if len(parts) == 3 && protoreflect.FullName(parts[1]).IsValid() && protoreflect.Name(parts[2]).IsValid() {
			t.Service, t.Method = parts[1], parts[2]
			return t, nil
		}
		err = errs.New("validation_error", "not a gRPC method: "+strconv.Quote(s), targetFix)
	}
	return Target{}, err
}
