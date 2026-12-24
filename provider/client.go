package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/boundedhttp"
)

// Client sends requests to one Endpoint and nowhere else. If the endpoint is
// declared local, every connection must be to a local address.
type Client struct {
	endpoint Endpoint
	http     *boundedhttp.Client
}

// NewClient limits each call's total time and the size of its answer in bytes.
func NewClient(e Endpoint, timeout time.Duration, maxResponse int) (*Client, error) {
	if e.url == "" {
		return nil, InvalidEndpoint
	}
	c, err := boundedhttp.New(boundedhttp.Options{
		Timeout:     timeout,
		MaxResponse: maxResponse,
		LocalOnly:   e.hosting != core.HostingHosted,
	})
	if err != nil {
		return nil, InvalidHTTPLimits
	}
	return &Client{e, c}, nil
}

// PostJSON sends in to path, such as "/chat", which is added to the endpoint's
// own, and decodes the answer into out. It makes one attempt. Its errors are *core.ProviderError.
//
// Decoding accepts missing fields, so the adapter must check for what it needs.
func (c *Client) PostJSON(ctx context.Context, path string, header http.Header, in, out any) error {
	body, err := json.Marshal(in)
	// A path such as ".example.com" would change the host, and one with ".."
	// would leave the destination that was opted in to.
	if err != nil || !validPath(path) {
		return &core.ProviderError{Kind: core.ProviderRefused}
	}
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")

	res, err := c.http.Do(withoutValues{ctx}, http.MethodPost, c.endpoint.url+path, h, body)
	if err != nil {
		return &core.ProviderError{Kind: failureKind(err), NotSent: notSent(err)}
	}
	if res.Status >= 400 {
		return &core.ProviderError{Kind: statusKind(res.Status), RetryAfter: res.RetryAfter}
	}
	if json.Unmarshal(res.Body, out) != nil {
		return &core.ProviderError{Kind: core.ProviderBadResponse}
	}
	return nil
}

// withoutValues keeps a context's cancellation and deadline but hides its values.
// An httptrace hook among them would be shown the key in the request's header.
type withoutValues struct{ context.Context }

func (withoutValues) Value(any) any { return nil }

// notSent reports whether the request certainly never left: there was no
// connection to send it on.
func notSent(err error) bool {
	return errors.Is(err, boundedhttp.NotConnected) || errors.Is(err, boundedhttp.UnknownHost) ||
		errors.Is(err, boundedhttp.Blocked)
}

func failureKind(err error) core.ProviderErrorKind {
	switch {
	case errors.Is(err, boundedhttp.Timeout):
		return core.ProviderTimeout
	case errors.Is(err, boundedhttp.InvalidRequest):
		return core.ProviderRefused
	case errors.Is(err, boundedhttp.TooLarge), errors.Is(err, boundedhttp.BadResponse):
		return core.ProviderBadResponse
	}
	return core.ProviderUnavailable
}

// statusKind matches Conch RPG's mapping, plus 413.
func statusKind(status int) core.ProviderErrorKind {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return core.ProviderAuth
	case http.StatusTooManyRequests:
		return core.ProviderRateLimited
	case http.StatusBadRequest, http.StatusNotFound,
		http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return core.ProviderRefused
	}
	return core.ProviderUnavailable
}

// Usage returns nil, meaning unknown, unless both counts are present and neither
// is negative. An unknown call is charged in full.
func Usage(input, output *int) *core.Usage {
	if input == nil || output == nil || *input < 0 || *output < 0 {
		return nil
	}
	return &core.Usage{InputTokens: *input, OutputTokens: *output}
}
