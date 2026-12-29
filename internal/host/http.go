package host

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
)

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (r *Real) HTTP(ctx context.Context, q HTTPRequest) (*HTTPResponse, error) {
	req, err := http.NewRequestWithContext(ctx, q.Method, q.URL, bytes.NewReader(q.Body))
	if err != nil {
		return nil, errs.New("http_error", "cannot build the request: "+urlText(err), "check the method and the URL")
	}
	for k, v := range q.Headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e := errs.New("http_error", req.Method+" "+req.URL.Host+" failed: "+urlText(err), "check the host name, the network and that the service is running")
		e.Retryable = true
		return nil, e
	}
	defer resp.Body.Close()
	if resp.ContentLength > MaxBody {
		return nil, tooLarge("the response from " + req.URL.Host)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e := errs.New("http_error", "reading the response from "+req.URL.Host+" failed: "+urlText(err), "try again")
		e.Retryable = true
		return nil, e
	}
	if len(b) > MaxBody {
		return nil, tooLarge("the response from " + req.URL.Host)
	}
	h := map[string]string{}
	for k, v := range resp.Header {
		h[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	return &HTTPResponse{Status: resp.StatusCode, Headers: h, Body: b, ContentType: resp.Header.Get("Content-Type")}, nil
}

// urlText drops the URL that net/http puts in its errors, because a query string may hold a secret.
func urlText(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}
