package boundedhttp

import (
	"net/http"
	"strings"
)

// Headers that net/http must decide alone, because they say where a request goes
// and where it ends.
var reserved = map[string]bool{
	"Host":              true,
	"Content-Length":    true,
	"Transfer-Encoding": true,
	"Connection":        true,
	"Trailer":           true,
}

// cleanHeader returns a copy with canonical names. net/http recognizes its own
// headers only in that spelling, and would send "content-length" next to the
// real one. ok is false for a reserved, repeated or malformed name, and for a
// value that could end its line.
func cleanHeader(h http.Header) (clean http.Header, ok bool) {
	clean = make(http.Header, len(h))
	for name, values := range h {
		if name == "" || strings.Trim(name, tokenChars) != "" {
			return nil, false
		}
		name = http.CanonicalHeaderKey(name)
		if _, repeated := clean[name]; repeated || reserved[name] {
			return nil, false
		}
		for _, v := range values {
			for _, c := range []byte(v) {
				if (c < ' ' && c != '\t') || c == 0x7f {
					return nil, false
				}
			}
			clean[name] = append(clean[name], v)
		}
	}
	return clean, true
}

const tokenChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!#$%&'*+-.^_`|~"
