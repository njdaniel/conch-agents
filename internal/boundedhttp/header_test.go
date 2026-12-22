package boundedhttp

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func TestHeadersThatAreRefused(t *testing.T) {
	url := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("sent %v", r.Header) })
	for _, h := range []http.Header{
		{"Host": {"x"}}, {"host": {"x"}},
		{"Content-Length": {"0"}}, {"content-length": {"0"}},
		{"Transfer-Encoding": {"chunked"}}, {"transfer-encoding": {"chunked"}},
		{"Connection": {"keep-alive"}}, {"cONNECTION": {"close"}},
		{"Trailer": {"X"}}, {"trailer": {"X"}},
		{"X-A": {"1"}, "x-a": {"2"}}, // which one wins would be chance
		{"": {"x"}}, {"X Y": {"x"}}, {"X:": {"x"}}, {"X\r\nEvil": {"x"}}, {"\u00e9": {"x"}},
		{"X": {sentinel + "\n"}}, {"X": {"a\r\nEvil: 1"}}, {"X": {"ok", "\x00"}}, {"X": {"\x7f"}},
	} {
		_, err := client(t, Options{}).Do(context.Background(), "POST", url, h, []byte("body"))
		if err != error(InvalidRequest) {
			t.Errorf("%q: got %v", h, err)
		}
	}
}

func TestHeadersAreCanonical(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Values("User-Agent"); len(v) != 1 || v[0] != "mine" {
			t.Errorf("User-Agent is %q", v)
		}
		if v := r.Header.Values("X-Two"); len(v) != 2 {
			t.Errorf("X-Two is %q", v)
		}
		_, _ = io.WriteString(w, "ok")
	})
	h := http.Header{"user-agent": {"mine"}, "x-two": {"a\tb", "c"}}
	if _, err := client(t, Options{}).Do(context.Background(), "GET", url, h, nil); err != nil {
		t.Fatal(err)
	}
	if want := (http.Header{"user-agent": {"mine"}, "x-two": {"a\tb", "c"}}); !reflect.DeepEqual(h, want) {
		t.Error("the caller's header was changed")
	}
}
