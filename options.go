package twitg0

import "github.com/sadewadee/twitg0/internal/core"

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
