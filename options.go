package twitg0

import (
	"time"

	"github.com/sadewadee/twitg0/internal/core"
)

// Doer is the HTTP transport the client sends requests through. *http.Client
// satisfies it. Plug in a TLS-impersonating client here when x.com answers
// 403 with a Cloudflare page to Go's own TLS fingerprint (see the
// impersonate package).
//
// The Doer must not follow redirects on its own and must not keep a cookie
// jar: the client does both, so that cookies only ever reach x.com hosts.
type Doer = core.Doer

// Response is a fully read HTTP response.
type Response = core.Response

// Option configures a Client.
type Option = core.Option

// WithLanguage sets the language code sent with API requests (default
// "en-US").
func WithLanguage(lang string) Option { return core.WithLanguage(lang) }

// WithUserAgent overrides the User-Agent header.
func WithUserAgent(ua string) Option { return core.WithUserAgent(ua) }

// WithProxy routes requests through a proxy, e.g. "http://user:pass@host:8080"
// or "socks5://host:1080". It has no effect together with WithHTTPClient.
func WithProxy(proxyURL string) Option { return core.WithProxy(proxyURL) }

// WithHTTPClient replaces the transport. See Doer for the contract.
func WithHTTPClient(d Doer) Option { return core.WithHTTPClient(d) }

// Retry says how calls are repeated when they fail for a reason that may
// pass: a read that hit a server error or a dropped connection is repeated
// with backoff, and a 429 can wait for the rate-limit window to reset.
// Writes (posting, liking, following...) are never repeated after a server
// error, since they may have gone through. The default is DefaultRetry.
type Retry = core.Retry

// DefaultRetry repeats a read that hit a server error or a dropped
// connection twice, starting one second apart, and returns a 429 at once.
var DefaultRetry = core.DefaultRetry

// WithRetry sets how failed calls are repeated. Retry{} turns it off.
//
//	twitg0.New(twitg0.WithRetry(twitg0.Retry{Attempts: 3, Backoff: time.Second, MaxRateLimitWait: 15 * time.Minute}))
func WithRetry(r Retry) Option { return core.WithRetry(r) }

// WithDelay waits a random time between min and max before every call, to
// keep an account's pace human - the more an account writes, the more it
// matters.
func WithDelay(min, max time.Duration) Option { return core.WithDelay(min, max) }
