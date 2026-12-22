package provider

import (
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
)

const (
	local  = core.HostingLocal
	hosted = core.HostingHosted
)

func TestLocalDeclaration(t *testing.T) {
	for url, want := range map[string]error{
		"http://localhost:11434":          nil,
		"http://LOCALHOST:11434/":         nil,
		"http://127.0.0.1:8000/v1":        nil,
		"https://192.168.1.5/v1":          nil,
		"http://10.0.0.1":                 nil,
		"http://[::1]:11434":              nil,
		"http://[fd12::1]":                nil,
		"http://8.8.8.8":                  NotLocal,
		"http://100.64.0.1":               NotLocal,
		"http://[2606:4700::1]":           NotLocal,
		"https://api.example.com":         NotLocal,
		"http://ollama.lan":               NotLocal, // a name, whatever it means today
		"http://localhost.example.com":    NotLocal,
		"http://foo.localhost":            NotLocal,
		"http://169.254.169.254":          ForbiddenAddress,
		"http://169.254.1.1":              ForbiddenAddress,
		"http://0.0.0.0:11434":            ForbiddenAddress,
		"http://[::]:11434":               ForbiddenAddress,
		"http://[fe80::1]":                ForbiddenAddress,
		"http://[fd00:ec2::254]":          ForbiddenAddress,
		"http://[::ffff:127.0.0.1]":       InvalidEndpoint, // one spelling only
		"http://[::ffff:169.254.169.254]": InvalidEndpoint,
		"http://[fe80::1%25eth0]":         InvalidEndpoint,
		"http://127.1":                    InvalidEndpoint,
		"http://2130706433":               InvalidEndpoint,
		"http://localhost.":               InvalidEndpoint,
		"http://user:pw@localhost":        InvalidEndpoint,
		"http://localhost/v1?key=x":       InvalidEndpoint,
		"http://localhost/v1#x":           InvalidEndpoint,
		"http://localhost/a/../b":         InvalidEndpoint,
		"http://localhost/a//b":           InvalidEndpoint,
		"http://localhost/%2e%2e/b":       InvalidEndpoint,
		"ftp://localhost":                 InvalidEndpoint,
		"localhost:11434":                 InvalidEndpoint,
		"":                                InvalidEndpoint,
	} {
		e, err := NewEndpoint(url, local, "")
		if err != want {
			t.Errorf("%s: got %v, want %v", url, err, want)
		}
		if err != nil && e != (Endpoint{}) {
			t.Errorf("%s: an endpoint came with the error", url)
		}
	}
}

func TestHostingMustBeDeclared(t *testing.T) {
	for _, h := range []core.Hosting{0, 3, 255} {
		if _, err := NewEndpoint("http://localhost", h, "http://localhost"); err != InvalidHosting {
			t.Errorf("%d: got %v", h, err)
		}
	}
}

func TestHostedOptIn(t *testing.T) {
	const url = "https://api.example.com/v1"
	for _, tc := range []struct {
		name, url, allowed string
		want               error
	}{
		{"matching", url, url, nil},
		{"same address, other spelling", url, "HTTPS://API.example.com:443/v1/", nil},
		{"public address", "https://8.8.8.8", "https://8.8.8.8", nil},
		// A gateway on this machine that forwards to a hosted model.
		{"gateway", "https://127.0.0.1:4000", "https://127.0.0.1:4000", nil},

		{"missing", url, "", HostedNotAllowed},
		{"not an address", url, "true", HostedNotAllowed},
		{"wildcard", url, "https://*", HostedNotAllowed},
		{"host changed", "https://api.example.net/v1", url, HostedNotAllowed},
		{"subdomain", "https://eu.api.example.com/v1", url, HostedNotAllowed},
		{"port changed", "https://api.example.com:8443/v1", url, HostedNotAllowed},
		{"path changed", "https://api.example.com/v2", url, HostedNotAllowed},
		{"path case changed", "https://api.example.com/V1", url, HostedNotAllowed},
		{"path added", url, "https://api.example.com", HostedNotAllowed},
		{"opt-in to http", url, "http://api.example.com/v1", HostedNotAllowed},

		{"plain http", "http://api.example.com/v1", "http://api.example.com/v1", HTTPSRequired},
		{"plain http gateway", "http://127.0.0.1:4000", "http://127.0.0.1:4000", HTTPSRequired},
		{"metadata", "https://169.254.169.254", "https://169.254.169.254", ForbiddenAddress},
		{"unspecified", "https://[::]", "https://[::]", ForbiddenAddress},
	} {
		e, err := NewEndpoint(tc.url, hosted, tc.allowed)
		if err != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
		if err == nil && e.Hosting() != hosted {
			t.Errorf("%s: hosting is %v", tc.name, e.Hosting())
		}
	}
}

func TestEndpointURL(t *testing.T) {
	e, err := NewEndpoint("HTTP://LocalHost:080/Api/v1/", local, "")
	if err != nil || e.URL() != "http://localhost/Api/v1" || e.Hosting() != local {
		t.Errorf("got %q %v, %v", e.URL(), e.Hosting(), err)
	}
}

func TestConfigErrorsAreCodes(t *testing.T) {
	for i := range 256 {
		if s := ConfigError(i).Error(); strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_: ") != "" {
			t.Errorf("ConfigError(%d) = %q", i, s)
		}
	}
}
