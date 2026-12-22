// Package provider decides where a model may run, and makes the HTTP calls that
// model adapters share. The interface that adapters implement is core.Provider.
package provider

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/internal/boundedhttp"
)

// ConfigError is why a provider's settings were refused. It never repeats them.
type ConfigError uint8

const (
	InvalidEndpoint   ConfigError = iota + 1
	InvalidHosting                // neither local nor hosted was declared
	NotLocal                      // declared local, but the address or the model isn't
	ForbiddenAddress              // link-local, cloud metadata or unspecified
	HTTPSRequired                 // hosted, but not https
	HostedNotAllowed              // hosted, without an opt-in for this destination
	InvalidHTTPLimits             // a zero, negative or excessive limit
	InvalidModel                  // the model's name or one of its settings is malformed
)

var configErrors = [...]string{
	InvalidEndpoint:   "invalid_endpoint",
	InvalidHosting:    "invalid_hosting",
	NotLocal:          "not_local",
	ForbiddenAddress:  "forbidden_address",
	HTTPSRequired:     "https_required",
	HostedNotAllowed:  "hosted_not_allowed",
	InvalidHTTPLimits: "invalid_http_limits",
	InvalidModel:      "invalid_model",
}

func (e ConfigError) Error() string {
	if int(e) < len(configErrors) && configErrors[e] != "" {
		return "provider config: " + configErrors[e]
	}
	return "provider config: invalid"
}

// Endpoint is a model server's address that has passed the hosting rules. The
// zero Endpoint is refused by NewClient.
type Endpoint struct {
	url     string
	hosting core.Hosting
}

// URL is the normalized address, without a trailing slash. It is safe to show.
func (e Endpoint) URL() string { return e.url }

// Hosting is what the operator declared, which is what people must be told.
func (e Endpoint) Hosting() core.Hosting { return e.hosting }

// NewEndpoint applies the rules in docs/SECURITY.md section 6.
//
// The operator declares the hosting, because an address can't prove where text
// ends up: a gateway on this machine may forward it. Only a declaration that is
// plainly wrong is refused.
//
// allowHosted is the operator's opt-in to a hosted model, and names the one
// address it covers, path included. It is a separate setting so that changing
// the endpoint alone voids it. Never fill it in from the endpoint, except for an
// application whose own configuration already records consent.
func NewEndpoint(rawURL string, hosting core.Hosting, allowHosted string) (Endpoint, error) {
	if hosting != core.HostingLocal && hosting != core.HostingHosted {
		return Endpoint{}, InvalidHosting
	}
	address, u, err := normalize(rawURL)
	if err != nil {
		return Endpoint{}, err
	}

	host := u.Hostname()
	local := host == "localhost" // checked again on every connection
	if ip, err := netip.ParseAddr(host); err == nil {
		if boundedhttp.IsForbidden(ip) {
			return Endpoint{}, ForbiddenAddress
		}
		local = boundedhttp.IsLocal(ip)
	}

	if hosting == core.HostingLocal {
		if !local {
			return Endpoint{}, NotLocal
		}
		return Endpoint{address, hosting}, nil
	}
	if u.Scheme != "https" {
		return Endpoint{}, HTTPSRequired
	}
	if allowed, _, err := normalize(allowHosted); err != nil || allowed != address {
		return Endpoint{}, HostedNotAllowed
	}
	return Endpoint{address, hosting}, nil
}

// normalize returns the one accepted spelling of an endpoint. Unlike a Conch
// server's address, it may have a path, such as "/v1". Paths that a server could
// read in two ways are refused.
func normalize(raw string) (string, *url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return "", nil, InvalidEndpoint
	}
	origin, err := core.NormalizeOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return "", nil, InvalidEndpoint
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path != "" && !validPath(path) {
		return "", nil, InvalidEndpoint
	}
	clean, err := url.Parse(origin + path)
	if err != nil {
		return "", nil, InvalidEndpoint
	}
	return origin + path, clean, nil
}

// validPath accepts a slash before each of one or more plain segments. It
// refuses "..", escapes and anything that would start a query or a fragment.
func validPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/")
	if !ok {
		return false
	}
	for segment := range strings.SplitSeq(rest, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.Trim(segment, pathChars) != "" {
			return false
		}
	}
	return true
}

const pathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
