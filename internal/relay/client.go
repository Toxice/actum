package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
)

func (c *Client) send(ctx context.Context, relayURL, targetHubKey, route string, envelope []byte) ([]byte, *errs.Error) {
	base, e := normalizeOrigin(relayURL)
	if e != nil {
		return nil, e
	}
	if !seal.ValidPublic(targetHubKey) {
		return nil, errs.New("validation_error", "invalid target hub_key", "re-pair with this peer")
	}
	if !allowedRoutes[route] {
		return nil, errs.New("bad_route", "unsupported relay route "+route, "use a supported sealed route")
	}
	endpoint := base + "/relay/v1/send/" + url.PathEscape(targetHubKey) + "?route=" + url.QueryEscape(route)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(envelope))
	if err != nil {
		return nil, errs.New("internal_error", "cannot build relay request: "+err.Error(), "check the relay URL in Ostiofile")
	}
	req.Header.Set("Content-Type", seal.ContentType)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &errs.Error{
			Code:      "relay_unreachable",
			Message:   "cannot reach relay " + base + ": " + err.Error(),
			Fix:       "check your network connection and that the relay is running",
			Retryable: true,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		if !isSealedContentType(resp.Header.Get("Content-Type")) {
			return nil, errs.New("bad_response", "relay returned unexpected Content-Type "+resp.Header.Get("Content-Type"),
				"verify that "+base+" is an Ostio relay")
		}
		ans, err := readLimited(resp.Body, DefaultMaxBody)
		if err != nil {
			return nil, errs.New("bad_response", "failed to read relay reply: "+err.Error(), "try again")
		}
		return ans, nil
	}

	return nil, parseRelayError(resp, base)
}

func parseRelayError(resp *http.Response, base string) *errs.Error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	var we wireError
	_ = json.Unmarshal(body, &we)
	code := strings.TrimSpace(we.Error.Code)
	msg := strings.TrimSpace(we.Error.Message)
	if code == "" {
		code = fmt.Sprintf("relay_http_%d", resp.StatusCode)
	}
	if msg == "" {
		msg = fmt.Sprintf("relay %s returned HTTP %d", base, resp.StatusCode)
	}
	fix := "check that both hubs are running ostio up against the same relay"
	retryable := false
	switch code {
	case "peer_offline":
		fix = "ask your teammate to run ostio up"
		retryable = true
	case "peer_busy", "rate_limited", "gateway_timeout", "shutting_down":
		fix = "wait a moment and try again"
		retryable = true
	case "forbidden":
		fix = "ask the relay administrator to add your hub public key with --allow-key"
	}
	return &errs.Error{
		Code:      code,
		Message:   msg,
		Fix:       fix,
		Status:    resp.StatusCode,
		Retryable: retryable,
	}
}
