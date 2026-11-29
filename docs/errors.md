# Errors

Every failure X causes matches a sentinel error with `errors.Is`, and carries details in a `*twitg0.APIError`:

```go
var apiErr *twitg0.APIError
if errors.As(err, &apiErr) {
    apiErr.Kind       // the sentinel
    apiErr.StatusCode // HTTP status, 0 when X answered 200 with an errors array
    apiErr.Code       // X's error code, 0 when absent
    apiErr.Message    // X's message
    apiErr.RateLimitReset() // unix time the rate-limit window resets, 0 if unknown
}
```

Specific errors wrap broad ones: an `ErrAutomated` also matches `ErrForbidden`, an `ErrActionLimit` also matches `ErrTooManyRequests`. Check the most specific error you care about first.

## What to do about an error

```go
switch {
case twitg0.IsThrottled(err):
    // A rate limit, a daily cap, or an action judged automated:
    // rest this account; do not repeat the call right away.
case twitg0.IsSessionProblem(err):
    // Cookies expired or rejected, account locked or suspended:
    // fix it in a browser, then export the cookies again.
case errors.Is(err, twitg0.ErrNotFound), errors.Is(err, twitg0.ErrUserNotFound),
    errors.Is(err, twitg0.ErrTweetUnavailable):
    // Gone, or not visible to this account.
}
```

## The session

| Error | Meaning | What to do |
| --- | --- | --- |
| `ErrUnauthorized` | X rejected the credentials (HTTP 401; codes 32, 89, 215, 353) | export fresh cookies |
| `ErrInvalidSession` | x.com served the logged-out page: cookies missing, expired or rejected | export fresh cookies |
| `ErrAccountLocked` | the account is locked (code 326) or sent to `/account/access` | unlock it in a browser, or set a captcha solver with `captcha.Use` |
| `ErrNoCaptchaSolver` | `client.Unlock` was called without a captcha solver | `captcha.Use(client, solver)` first |
| `ErrAccountSuspended` | the account is suspended | nothing the client can do |
| `ErrClientTransaction` | the `x-client-transaction-id` handshake failed | call `client.RefreshTransaction()`; check your network |
| `ErrLoginRetired` | `login.Login` ran the onboarding flow and X refused it (code 366), or the flow could not start without cookies | use cookies |

## Throttling

| Error | Meaning | What to do |
| --- | --- | --- |
| `ErrTooManyRequests` | rate limited (HTTP 429, code 88) | wait until `RateLimitReset()`; or `WithRetry` with `MaxRateLimitWait` |
| `ErrActionLimit` | a daily cap on tweets or follows (codes 161, 185, 344) | stop that action for the day |
| `ErrAutomated` | X judged the action automated (code 226) | rest the account; slow down with `WithDelay` |

## The thing asked for

| Error | Meaning |
| --- | --- |
| `ErrNotFound` | HTTP 404. One that comes and goes for the same call is almost always a stale transaction key: call `client.RefreshTransaction()` |
| `ErrUserNotFound` | no such user |
| `ErrUserUnavailable` | the user exists but is unavailable (suspended, deactivated) |
| `ErrTweetUnavailable` | the tweet does not exist or is hidden from this account (codes 144, 385) |
| `ErrProtected` | a protected account that does not share with this one (code 179) |

## Writes

| Error | Meaning |
| --- | --- |
| `ErrCouldNotTweet` | the tweet was refused; the two below wrap it |
| `ErrDuplicateTweet` | the same text was posted recently (code 187) |
| `ErrTweetTooLong` | over the account's length limit (code 186) |
| `ErrInvalidMedia` | the upload was rejected or failed processing (code 324) |
| `ErrAlreadyDone` | already liked or retweeted (codes 139, 327), reported with an HTTP error status. A 200 answer that carries the same code in its body is a success, as in twifork: `Favorite`, `Retweet` and the other simple mutations do not turn it into an error |
| `ErrCannotDM` | the recipient does not take messages from this account (codes 150, 349) |
| `ErrReplyRestricted` | the conversation's reply settings exclude this account (code 433) |

## Transport and other

| Error | Meaning |
| --- | --- |
| `ErrForbidden` | HTTP 403. With a Cloudflare HTML page in `Message`, X rejected your network or TLS fingerprint: see [Transport](transport.md) |
| `ErrBadRequest` | HTTP 400: usually a query id or feature flag X rotated; update twitg0 |
| `ErrServer` | HTTP 5xx or X over capacity (codes 130, 131); reads are retried automatically |
| `ErrRequestTimeout` | HTTP 408 |
| `ErrTwitter` | any other failure X reported |
| `ErrDetached` | a model method was called on an object not fetched through a client |
| `ErrPoolExhausted` | no account in a `Pool` could take the call; it wraps the last account's error |
| `streaming.ErrStreamClosed` | the streaming session was closed |
| `spaces.ErrSpace`, `spaces.ErrProxseeAuth` | a Spaces service failed, or its login did |

## Over HTTP

`twitg0 serve` maps these onto status codes with a JSON body; see [REST API](rest-api.md#errors).
