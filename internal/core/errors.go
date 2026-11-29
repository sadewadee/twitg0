package core

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/transaction"
)

// Sentinel errors. Every error the client returns for an X-side failure
// matches one of these with errors.Is; *APIError carries the details.
//
// The specific errors below are picked from X's error code; each wraps the
// broad kind the HTTP status gives, so errors.Is(err, ErrForbidden) still
// holds for an ErrAutomated. Codes: 32/89/215/353 credentials, 88 rate
// limit, 130/131 over capacity, 139/327 already done, 144/385 no such
// tweet, 150/349 cannot DM, 161/185/344 daily limits, 179 protected,
// 186 too long, 187 duplicate, 226 looks automated, 326 locked, 433 reply
// restricted.
//
// A 404 that comes and goes for the same call is almost always a stale
// x-client-transaction-id key; call Client.RefreshTransaction.
var (
	ErrBadRequest       = errors.New("bad request")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrForbidden        = errors.New("forbidden")
	ErrNotFound         = errors.New("not found")
	ErrRequestTimeout   = errors.New("request timeout")
	ErrTooManyRequests  = errors.New("too many requests")
	ErrServer           = errors.New("server error")
	ErrTwitter          = errors.New("twitter error")
	ErrCouldNotTweet    = errors.New("could not tweet")
	ErrDuplicateTweet   = fmt.Errorf("duplicate tweet: %w", ErrCouldNotTweet)
	ErrTweetUnavailable = errors.New("tweet not available")
	ErrInvalidMedia     = errors.New("invalid media")
	ErrUserNotFound     = errors.New("user not found")
	ErrUserUnavailable  = errors.New("user unavailable")
	ErrAccountSuspended = errors.New("account suspended")
	ErrLoginRetired     = errors.New("password login is retired by X; use cookies")

	// ErrAutomated: X judged the action automated (code 226) and refused
	// it. Slow down; repeating it at once makes things worse.
	ErrAutomated = fmt.Errorf("action looks automated: %w", ErrForbidden)
	// ErrActionLimit: a daily cap on tweets or follows was reached (codes
	// 161, 185, 344). It is a rate limit that does not reset within the
	// hour.
	ErrActionLimit = fmt.Errorf("daily action limit reached: %w", ErrTooManyRequests)
	// ErrAlreadyDone: the action was already in effect - the tweet was
	// already liked or retweeted (codes 139, 327).
	ErrAlreadyDone = fmt.Errorf("already done: %w", ErrForbidden)
	// ErrProtected: the account is protected and does not share its tweets
	// with this one (code 179).
	ErrProtected = fmt.Errorf("protected account: %w", ErrForbidden)
	// ErrCannotDM: the recipient does not accept messages from this account
	// (codes 150, 349).
	ErrCannotDM = fmt.Errorf("cannot send direct messages to this user: %w", ErrForbidden)
	// ErrReplyRestricted: the conversation's reply settings exclude this
	// account (code 433).
	ErrReplyRestricted = fmt.Errorf("replies to this conversation are restricted: %w", ErrForbidden)
	// ErrTweetTooLong: the text is over the account's limit (code 186).
	ErrTweetTooLong = fmt.Errorf("tweet too long: %w", ErrCouldNotTweet)
	// ErrDetached: a method was called on an object that was not built by
	// a call, so it has no client to make requests with.
	ErrDetached = errors.New("twitg0: this object is not attached to a client")

	// ErrAccountLocked: the account is locked (usually an Arkose challenge)
	// or bounced to /account/access.
	ErrAccountLocked = transaction.ErrAccountLocked
	// ErrClientTransaction: the x-client-transaction-id handshake failed.
	ErrClientTransaction = transaction.ErrHandshake
	// ErrInvalidSession: x.com served the logged-out page; cookies are
	// missing, expired or rejected. It also matches ErrClientTransaction.
	ErrInvalidSession = transaction.ErrInvalidSession
)

// APIError describes a failed call. errors.Is(err, ErrNotFound) etc. work
// through Unwrap.
type APIError struct {
	Kind       error       // one of the sentinel errors above
	StatusCode int         // HTTP status, 0 when the failure was in the body
	Code       int         // X error code from the body, 0 when absent
	Message    string      // human readable message
	Header     http.Header // response headers, when there was a response
}

func (e *APIError) Error() string {
	s := e.Kind.Error()
	if e.StatusCode != 0 {
		s += " (status " + strconv.Itoa(e.StatusCode) + ")"
	}
	if e.Code != 0 {
		s += " (code " + strconv.Itoa(e.Code) + ")"
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func (e *APIError) Unwrap() error { return e.Kind }

// RateLimitReset is the unix time at which the rate limit window resets,
// or 0 when the response did not say.
func (e *APIError) RateLimitReset() int64 {
	if e.Header == nil {
		return 0
	}
	v, _ := strconv.ParseInt(e.Header.Get("x-rate-limit-reset"), 10, 64)
	return v
}

func NewErr(kind error, format string, args ...any) *APIError {
	return &APIError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

var errorCodeKinds = map[int]error{
	32:  ErrUnauthorized,
	88:  ErrTooManyRequests,
	89:  ErrUnauthorized,
	130: ErrServer,
	131: ErrServer,
	139: ErrAlreadyDone,
	144: ErrTweetUnavailable,
	150: ErrCannotDM,
	161: ErrActionLimit,
	179: ErrProtected,
	185: ErrActionLimit,
	186: ErrTweetTooLong,
	187: ErrDuplicateTweet,
	215: ErrUnauthorized,
	226: ErrAutomated,
	324: ErrInvalidMedia,
	327: ErrAlreadyDone,
	344: ErrActionLimit,
	349: ErrCannotDM,
	353: ErrUnauthorized,
	385: ErrTweetUnavailable,
	433: ErrReplyRestricted,
}

// CodeKind is the error X's code names, narrowed to kinds that agree with
// the HTTP status's kind (statusKind nil for a 200): a code never turns a
// 404 into something errors.Is(err, ErrNotFound) no longer matches.
func CodeKind(code int, statusKind error) (error, bool) {
	kind, ok := errorCodeKinds[code]
	if !ok {
		return nil, false
	}
	if statusKind != nil && !errors.Is(kind, statusKind) {
		return nil, false
	}
	return kind, true
}

// ErrorFromBody maps the `errors` array of a response to a typed error, or
// nil when none of the codes is one we recognise.
func ErrorFromBody(errs []any) error {
	for _, e := range errs {
		m, _ := e.(map[string]any)
		code := int(jsonx.Int(m, "code"))
		kind, ok := errorCodeKinds[code]
		if !ok {
			code = int(jsonx.Int(m, "extensions", "code"))
			kind, ok = errorCodeKinds[code]
		}
		if ok {
			return &APIError{Kind: kind, Code: code, Message: jsonx.Str(m, "message")}
		}
	}
	return nil
}

// BodyError turns the `errors` array of a response body into an error: a
// typed one when X sent a code the client knows (duplicate tweet, invalid
// media), otherwise kind with X's own message - or fallback when X sent
// none.
func BodyError(errs []any, kind error, fallback string) error {
	if err := ErrorFromBody(errs); err != nil {
		return err
	}
	first := jsonx.Map(errs, 0)
	code := int(jsonx.Int(first, "code"))
	if code == 0 {
		code = int(jsonx.Int(first, "extensions", "code"))
	}
	msg := jsonx.FirstNonEmpty(jsonx.Str(first, "message"), fallback)
	if msg == "" && first != nil {
		msg = MustJSON(first)
	}
	return &APIError{Kind: kind, Code: code, Message: msg}
}

// FatalBodyError is the error for a GraphQL response whose errors left
// nothing usable behind (see jsonx.FatalErrors), or nil. X answers 200 with an
// `errors` array and empty data when it refuses a mutation; that is the
// only sign of the failure.
func FatalBodyError(resp any, required, fallback string) error {
	if errs := jsonx.FatalErrors(resp, required); len(errs) > 0 {
		return BodyError(errs, ErrTwitter, fallback)
	}
	return nil
}

func StatusKind(status int) error {
	switch {
	case status == 400:
		return ErrBadRequest
	case status == 401:
		return ErrUnauthorized
	case status == 403:
		return ErrForbidden
	case status == 404:
		return ErrNotFound
	case status == 408:
		return ErrRequestTimeout
	case status == 429:
		return ErrTooManyRequests
	case status >= 500 && status < 600:
		return ErrServer
	default:
		return ErrTwitter
	}
}

// MissingError is the error for a response without the object that was
// asked for: X's explanation when it sent one, kind with msg otherwise.
func MissingError(resp any, kind error, msg string) error {
	if errs := jsonx.Slice(resp, "errors"); len(errs) > 0 {
		return BodyError(errs, ErrTwitter, msg)
	}
	return NewErr(kind, "%s", msg)
}

// IsThrottled reports whether X asked the account to slow down: a rate
// limit, a daily action cap or an action judged automated. Pause the
// account rather than repeating the call.
func IsThrottled(err error) bool {
	return errors.Is(err, ErrTooManyRequests) || errors.Is(err, ErrAutomated)
}

// IsSessionProblem reports whether the session itself is no longer usable:
// cookies expired or rejected, or the account locked or suspended. Calls
// will keep failing until the account is fixed in a browser and the
// cookies exported again.
func IsSessionProblem(err error) bool {
	for _, kind := range []error{ErrUnauthorized, ErrInvalidSession, ErrAccountLocked, ErrAccountSuspended} {
		if errors.Is(err, kind) {
			return true
		}
	}
	return false
}
