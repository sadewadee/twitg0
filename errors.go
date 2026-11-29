package twitg0

import "github.com/sadewadee/twitg0/internal/core"

// Sentinel errors. Every error a call returns for an X-side failure matches
// one of these with errors.Is; *APIError carries the details.
//
// The specific errors (ErrAutomated, ErrActionLimit, ErrAlreadyDone,
// ErrProtected, ErrCannotDM, ErrReplyRestricted, ErrTweetTooLong, ...) come
// from X's error code and wrap the broad kind, so errors.Is(err,
// ErrForbidden) also holds for an ErrAutomated. IsThrottled and
// IsSessionProblem say what to do about an error.
//
// A 404 that comes and goes for the same call is almost always a stale
// x-client-transaction-id key; call Client.RefreshTransaction.
var (
	ErrNoCaptchaSolver   = core.ErrNoCaptchaSolver
	ErrBadRequest        = core.ErrBadRequest
	ErrUnauthorized      = core.ErrUnauthorized
	ErrForbidden         = core.ErrForbidden
	ErrNotFound          = core.ErrNotFound
	ErrRequestTimeout    = core.ErrRequestTimeout
	ErrTooManyRequests   = core.ErrTooManyRequests
	ErrServer            = core.ErrServer
	ErrTwitter           = core.ErrTwitter
	ErrCouldNotTweet     = core.ErrCouldNotTweet
	ErrDuplicateTweet    = core.ErrDuplicateTweet
	ErrTweetUnavailable  = core.ErrTweetUnavailable
	ErrInvalidMedia      = core.ErrInvalidMedia
	ErrUserNotFound      = core.ErrUserNotFound
	ErrUserUnavailable   = core.ErrUserUnavailable
	ErrAccountSuspended  = core.ErrAccountSuspended
	ErrLoginRetired      = core.ErrLoginRetired
	ErrAutomated         = core.ErrAutomated
	ErrActionLimit       = core.ErrActionLimit
	ErrAlreadyDone       = core.ErrAlreadyDone
	ErrProtected         = core.ErrProtected
	ErrCannotDM          = core.ErrCannotDM
	ErrReplyRestricted   = core.ErrReplyRestricted
	ErrTweetTooLong      = core.ErrTweetTooLong
	ErrDetached          = core.ErrDetached
	ErrAccountLocked     = core.ErrAccountLocked
	ErrClientTransaction = core.ErrClientTransaction
	ErrInvalidSession    = core.ErrInvalidSession
)

// APIError describes a failed call. errors.Is(err, ErrNotFound) etc. work
// through Unwrap.
type APIError = core.APIError

// IsThrottled reports whether X asked the account to slow down: a rate
// limit, a daily action cap or an action judged automated. Pause the
// account rather than repeating the call; for a plain rate limit,
// (*APIError).RateLimitReset says until when.
func IsThrottled(err error) bool { return core.IsThrottled(err) }

// IsSessionProblem reports whether the session itself is no longer usable:
// cookies expired or rejected, or the account locked or suspended. Calls
// keep failing until the account is fixed in a browser and its cookies are
// exported again.
func IsSessionProblem(err error) bool { return core.IsSessionProblem(err) }
