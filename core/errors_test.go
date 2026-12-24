package core

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"testing"
	"time"
)

// Every possible value of every error prints a code and nothing else.
func TestErrorTextIsACode(t *testing.T) {
	code := regexp.MustCompile(`^(input|provider|transport|state): [a-z_]+$`)
	for i := range 256 {
		n := uint8(i)
		for _, err := range []error{
			InputError(n), ProviderErrorKind(n), TransportErrorKind(n), StateError(n),
			&ProviderError{Kind: ProviderErrorKind(n), RetryAfter: time.Second},
			&TransportError{TransportErrorKind(n), time.Second},
		} {
			if !code.MatchString(err.Error()) {
				t.Errorf("%T(%d) = %q", err, n, err)
			}
		}
	}
}

// Fails if someone gives an error a field that could hold text or another error.
func TestErrorsCannotHoldText(t *testing.T) {
	for _, err := range []any{
		InputError(0), ProviderErrorKind(0), TransportErrorKind(0), StateError(0),
		ProviderError{}, TransportError{},
	} {
		typ := reflect.TypeOf(err)
		if typ.Kind() == reflect.Uint8 {
			continue
		}
		for i := range typ.NumField() {
			switch f := typ.Field(i); f.Type.Kind() {
			case reflect.Uint8, reflect.Int64, reflect.Bool:
			default:
				t.Errorf("%s.%s is a %s", typ, f.Name, f.Type)
			}
		}
	}
}

func TestProviderErrorKinds(t *testing.T) {
	want := []string{"timeout", "rate_limited", "auth", "refused", "bad_response", "unavailable"}
	if got := providerErrors[1:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestErrorsIs(t *testing.T) {
	err := fmt.Errorf("event 7: %w", &ProviderError{Kind: ProviderTimeout})
	if !errors.Is(err, ProviderTimeout) || errors.Is(err, ProviderAuth) || errors.Is(err, TransportTimeout) {
		t.Fatal("a wrapped provider error must match its own kind only")
	}
	if err := error(&TransportError{Kind: TransportTimeout}); !errors.Is(err, TransportTimeout) || errors.Is(err, ProviderTimeout) {
		t.Fatal("a transport error must match its own kind only")
	}
}
