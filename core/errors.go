package core

import "time"

// Every error in this package is a number from a closed set, with at most a
// delay beside it. None has a field for text or wraps another error, so none
// can carry a message, a prompt, a token or a key. An adapter that needs the
// underlying cause must reduce it to one of these kinds.
//
// Each kind is itself an error, so callers can test for it:
//
//	if errors.Is(err, core.ProviderRateLimited) { ... }

// InputError says which value was malformed. It never repeats the value.
type InputError uint8

const (
	InvalidOrigin InputError = iota + 1
	InvalidCommunity
	InvalidChannelID
	InvalidAudience
	InvalidPrincipalKind
	InvalidOutcome
)

var inputErrors = [...]string{
	InvalidOrigin:        "invalid_origin",
	InvalidCommunity:     "invalid_community",
	InvalidChannelID:     "invalid_channel_id",
	InvalidAudience:      "invalid_audience",
	InvalidPrincipalKind: "invalid_principal_kind",
	InvalidOutcome:       "invalid_outcome",
}

func (e InputError) Error() string { return "input: " + name(inputErrors[:], uint8(e)) }

// ProviderErrorKind is why a model call failed. Conch's ADR-023 and Conch RPG
// use the same six kinds.
type ProviderErrorKind uint8

const (
	ProviderTimeout ProviderErrorKind = iota + 1
	ProviderRateLimited
	ProviderAuth
	ProviderRefused
	ProviderBadResponse
	ProviderUnavailable
)

var providerErrors = [...]string{
	ProviderTimeout:     "timeout",
	ProviderRateLimited: "rate_limited",
	ProviderAuth:        "auth",
	ProviderRefused:     "refused",
	ProviderBadResponse: "bad_response",
	ProviderUnavailable: "unavailable",
}

func (k ProviderErrorKind) String() string { return name(providerErrors[:], uint8(k)) }
func (k ProviderErrorKind) Error() string  { return "provider: " + k.String() }

// ProviderError is what a Provider returns when a call fails.
type ProviderError struct {
	Kind ProviderErrorKind
	// NotSent means that the request certainly never reached the provider, so
	// it used no tokens. If that isn't certain, leave it false.
	NotSent bool
	// RetryAfter is zero if the provider gave none. It comes from outside, so a
	// caller must limit it: it may be negative or huge.
	RetryAfter time.Duration
}

func (e *ProviderError) Error() string { return e.Kind.Error() }
func (e *ProviderError) Unwrap() error { return e.Kind }

// TransportErrorKind is why a call to Conch failed.
type TransportErrorKind uint8

const (
	TransportTimeout      TransportErrorKind = iota + 1
	TransportUnavailable                     // no connection, or a server error
	TransportBadResponse                     // an answer that couldn't be understood
	TransportRateLimited                     // see RetryAfter
	TransportUnauthorized                    // the credential is missing, wrong or revoked
	TransportForbidden                       // the credential is good but doesn't allow this
	TransportNotFound                        // no such channel or message, or not visible
	TransportRejected                        // Conch refused the request itself
	TransportScopeChanged                    // the channel name now belongs to another channel
	TransportUnknownHost                     // the server's name couldn't be looked up
	TransportBlocked                         // the server's address isn't allowed, such as plain http to a public one
	TransportBotProfile                      // the agent has a bot profile, which this library doesn't support
)

var transportErrors = [...]string{
	TransportTimeout:      "timeout",
	TransportUnavailable:  "unavailable",
	TransportBadResponse:  "bad_response",
	TransportRateLimited:  "rate_limited",
	TransportUnauthorized: "unauthorized",
	TransportForbidden:    "forbidden",
	TransportNotFound:     "not_found",
	TransportRejected:     "rejected",
	TransportScopeChanged: "scope_changed",
	TransportUnknownHost:  "unknown_host",
	TransportBlocked:      "blocked",
	TransportBotProfile:   "bot_profile",
}

func (k TransportErrorKind) String() string { return name(transportErrors[:], uint8(k)) }
func (k TransportErrorKind) Error() string  { return "transport: " + k.String() }

// TransportError is what a Transport returns when a call fails.
type TransportError struct {
	Kind TransportErrorKind
	// RetryAfter is zero if Conch gave none. A caller must limit it, as with
	// ProviderError.
	RetryAfter time.Duration
}

func (e *TransportError) Error() string { return e.Kind.Error() }
func (e *TransportError) Unwrap() error { return e.Kind }

// StateError is why a State call failed.
type StateError uint8

const (
	StateLocked      StateError = iota + 1 // another process is using it
	StateMismatch                          // it belongs to another server, agent or channel
	StateNewerSchema                       // a newer version of the library wrote it
	StateCorrupt
	StateUnavailable // it couldn't be read or written
)

var stateErrors = [...]string{
	StateLocked:      "locked",
	StateMismatch:    "mismatch",
	StateNewerSchema: "newer_schema",
	StateCorrupt:     "corrupt",
	StateUnavailable: "unavailable",
}

func (e StateError) Error() string { return "state: " + name(stateErrors[:], uint8(e)) }

// name returns the code for i. Zero and unknown values are "invalid".
func name(names []string, i uint8) string {
	if int(i) < len(names) && names[i] != "" {
		return names[i]
	}
	return "invalid"
}
