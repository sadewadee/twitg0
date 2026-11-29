package twitg0

import "github.com/sadewadee/twitg0/internal/core"

// Sentinel errors. Every error a call returns for an X-side failure matches
// one of these with errors.Is; *APIError carries the details.
//
// A 404 that comes and goes for the same call is almost always a stale
// x-client-transaction-id key; call Client.RefreshTransaction.
var (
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
	ErrDetached          = core.ErrDetached
	ErrAccountLocked     = core.ErrAccountLocked
	ErrClientTransaction = core.ErrClientTransaction
	ErrInvalidSession    = core.ErrInvalidSession
)

// APIError describes a failed call. errors.Is(err, ErrNotFound) etc. work
// through Unwrap.
type APIError = core.APIError
