package core

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/transaction"
)

// Doer is the HTTP transport the client sends requests through. *http.Client
// satisfies it. Plug in a TLS-impersonating client here when x.com answers
// 403 with a Cloudflare page to Go's own TLS fingerprint.
//
// The Doer must not follow redirects on its own and must not keep a cookie
// jar: the client does both, so that cookies only ever reach x.com hosts.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Response is a fully read HTTP response.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

const (
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6_1) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15"
	guestUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"
	maxRedirects     = 10
)

// Session is the transport, cookie store and transaction-id state shared by
// the public twitg0.Client, logged in or guest.
type Session struct {
	http      Doer // read through doer(): SetProxy swaps it
	ownHTTP   bool // http was built by newDefaultHTTP
	language  string
	userAgent string
	token     string
	proxy     string
	tx        *transaction.ClientTransaction

	mu         sync.Mutex
	cookies    map[string]string
	lastHeader http.Header

	// guest marks a logged-out session that authenticates with a guest
	// token; the account-state checks (locked / suspended) stay off.
	guest      bool
	guestToken string
	actAs      string      // delegated account id, see SetActAs
	userID     string      // memoised id of the authenticated account
	ext        map[any]any // per-account state of other packages, see Ext

	unlock             func(ctx context.Context) error // see SetUnlocker
	retry              Retry                           // see WithRetry
	delayMin, delayMax time.Duration
}

// Option configures a Session.
type Option func(*Session) error

// WithLanguage sets the language code sent with API requests (default
// "en-US").
func WithLanguage(lang string) Option {
	return func(s *Session) error { s.language = lang; return nil }
}

// WithUserAgent overrides the User-Agent header.
func WithUserAgent(ua string) Option {
	return func(s *Session) error { s.userAgent = ua; return nil }
}

// WithProxy routes requests through a proxy, e.g. "http://user:pass@host:8080"
// or "socks5://host:1080". It has no effect together with WithHTTPClient.
func WithProxy(proxyURL string) Option {
	return func(s *Session) error {
		if u, err := url.Parse(proxyURL); err != nil || u.Host == "" {
			return fmt.Errorf("twitg0: invalid proxy url %q", proxyURL)
		}
		s.proxy = proxyURL
		return nil
	}
}

// WithHTTPClient replaces the transport. See Doer for the contract.
func WithHTTPClient(d Doer) Option {
	return func(s *Session) error { s.http = d; return nil }
}

// NewSession returns a logged-in session (guest false), to be given cookies,
// or a guest session, to be activated with Activate.
func NewSession(guest bool, opts []Option) (*Session, error) {
	userAgent, loggedOut := defaultUserAgent, false
	if guest {
		userAgent, loggedOut = guestUserAgent, true
	}
	s := &Session{
		guest:     guest,
		retry:     DefaultRetry,
		language:  "en-US",
		userAgent: userAgent,
		token:     api.Token,
		cookies:   map[string]string{},
		tx:        transaction.New(loggedOut),
	}
	for _, o := range opts {
		if err := o(s); err != nil {
			return nil, err
		}
	}
	if s.http == nil {
		s.http = newDefaultHTTP(s.proxy)
		s.ownHTTP = true
	}
	return s, nil
}

// newDefaultHTTP builds the client's own transport.
func newDefaultHTTP(proxyURL string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// HTTP/1.1 only. X's Cloudflare
	// rules recognise Go's HTTP/2 fingerprint (SETTINGS, window size,
	// pseudo-header order) and answer 403 with an HTML page on some paths -
	// measured on UserByRestId: blocked over h2, fine over h1. A
	// browser-shaped HTTP/2 needs the impersonate package.
	tr.ForceAttemptHTTP2 = false
	tr.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if proxyURL != "" {
		u, _ := url.Parse(proxyURL)
		tr.Proxy = http.ProxyURL(u)
	}
	// No overall Timeout: it would also cut long-lived streams. Slow
	// servers are bounded by the header timeout, callers by ctx.
	tr.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Proxy returns the proxy URL the client was configured with, or "".
func (s *Session) Proxy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proxy
}

// SetProxy switches the proxy for subsequent requests; "" goes direct
// (still honouring HTTPS_PROXY from the environment). It fails when the
// client was given its own transport with WithHTTPClient - configure the
// proxy on that transport instead.
func (s *Session) SetProxy(proxyURL string) error {
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err != nil || u.Host == "" {
			return fmt.Errorf("twitg0: invalid proxy url %q", proxyURL)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownHTTP {
		return errors.New("twitg0: the proxy belongs to the transport given to WithHTTPClient")
	}
	s.proxy = proxyURL
	s.http = newDefaultHTTP(proxyURL)
	return nil
}

// Transport is the HTTP transport requests currently go through.
func (s *Session) Transport() Doer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.http
}

// --- cookies ---
//
// The store is a flat name -> value map that is only ever sent to x.com and
// twitter.com hosts. A general purpose jar keeps one copy per host X answers
// from, and those copies drifting apart is what made rotating accounts fail
// with 403 code 353 upstream. Third-party hosts (abs.twimg.com, pbs.twimg.com)
// never see a cookie.

func cookieHost(host string) bool {
	for _, d := range []string{api.Domain, "twitter.com"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func (s *Session) Cookies() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.cookies))
	for k, v := range s.cookies {
		out[k] = v
	}
	return out
}

func (s *Session) RestoreCookies(c map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cookies = make(map[string]string, len(c))
	for k, v := range c {
		s.cookies[k] = v
	}
}

func (s *Session) Cookie(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cookies[name]
}

func (s *Session) SetCookie(name, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cookies[name] = value
}

// CookieHeader is the Cookie header for a request to an x.com host.
func (s *Session) CookieHeader() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.cookies))
	for k := range s.cookies {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
		parts[i] = k + "=" + s.cookies[k]
	}
	return strings.Join(parts, "; ")
}

// StoreResponseCookies keeps the cookies an x.com response sets.
func (s *Session) StoreResponseCookies(resp *http.Response) {
	cs := resp.Cookies()
	if len(cs) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range cs {
		if c.MaxAge < 0 || (!c.Expires.IsZero() && c.Expires.Before(time.Now())) {
			delete(s.cookies, c.Name)
			continue
		}
		s.cookies[c.Name] = c.Value
	}
}

// --- transport ---

var defaultHeaders = map[string]string{
	"Accept":          "*/*",
	"Accept-Encoding": "gzip, deflate",
	"Connection":      "keep-alive",
}

// decodeBody undoes the content encodings asked for in defaultHeaders.
// Asking for them explicitly turns off net/http's transparent gzip, so it
// is done here. A transport that already decoded the body says so with
// http.Response.Uncompressed (or by dropping Content-Encoding); that body is
// left alone.
func decodeBody(encoding string, data []byte) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(zr)
	case "deflate":
		// "deflate" is zlib by the RFC, raw DEFLATE in the wild.
		if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
			if out, err := io.ReadAll(zr); err == nil {
				return out, nil
			}
		}
		return io.ReadAll(flate.NewReader(bytes.NewReader(data)))
	}
	return data, nil
}

// Send performs one request without any API semantics: no transaction id,
// no error mapping. Cookies are attached for x.com hosts only.
func (s *Session) Send(ctx context.Context, method, rawURL string, header http.Header, body []byte, follow bool) (*Response, error) {
	for hop := 0; ; hop++ {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
		if err != nil {
			return nil, err
		}
		for k, v := range header {
			req.Header[k] = append([]string(nil), v...)
		}
		// Accept / Accept-Encoding / Connection on every request: a request
		// without them is one more thing that sets a client apart from the
		// ones X's edge usually sees.
		for k, v := range defaultHeaders {
			if req.Header.Get(k) == "" {
				req.Header.Set(k, v)
			}
		}
		isCookieHost := cookieHost(req.URL.Hostname())
		if isCookieHost {
			if ch := s.CookieHeader(); ch != "" {
				req.Header.Set("Cookie", ch)
			}
		}
		resp, err := s.Transport().Do(req)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err == nil && !resp.Uncompressed {
			data, err = decodeBody(resp.Header.Get("Content-Encoding"), data)
		}
		if err != nil {
			return nil, err
		}
		if isCookieHost {
			s.StoreResponseCookies(resp)
		}
		loc := resp.Header.Get("Location")
		if !follow || resp.StatusCode < 300 || resp.StatusCode >= 400 || loc == "" || hop >= maxRedirects {
			return &Response{StatusCode: resp.StatusCode, Header: resp.Header, Body: data}, nil
		}
		next, err := req.URL.Parse(loc)
		if err != nil {
			return nil, fmt.Errorf("twitg0: bad redirect location %q: %w", loc, err)
		}
		rawURL = next.String()
		if resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusPermanentRedirect {
			method, body = http.MethodGet, nil
			header = header.Clone()
			header.Del("Content-Type")
		}
	}
}

// Fetch implements transaction.Fetcher on top of send, so the handshake
// uses the same transport (and proxy / TLS impersonation) as everything else.
func (s *Session) Fetch(ctx context.Context, method, rawURL string, header http.Header, form url.Values, follow bool) (*transaction.Response, error) {
	var body []byte
	if form != nil {
		body = []byte(form.Encode())
		header = header.Clone()
		header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r, err := s.Send(ctx, method, rawURL, header, body, follow)
	if err != nil {
		return nil, err
	}
	return &transaction.Response{StatusCode: r.StatusCode, Body: r.Body}, nil
}

// --- API requests ---

// Call describes one API request. The zero value is a plain request with
// the client's base headers.
type Call struct {
	// Header replaces the base headers when non-nil.
	Header http.Header
	// Query is appended to the URL.
	Query url.Values
	// At most one body: JSON is marshalled, Form is urlencoded, Body is
	// sent as is with ContentType.
	JSON        any
	Form        url.Values
	Body        []byte
	ContentType string
	// NoRaise returns the response instead of an error for status >= 400.
	NoRaise bool
	// NoUnlock keeps a locked-account answer from starting the captcha
	// unlock; set by the unlock flow's own requests.
	NoUnlock bool
	// noUserState skips the suspended-or-rate-limited probe on 429; set by
	// the probe itself so it cannot recurse.
	noUserState bool
}

// EnsureTransaction runs the x-client-transaction-id handshake unless it
// already ran.
func (s *Session) EnsureTransaction(ctx context.Context) error {
	if s.tx.Inited() {
		return nil
	}
	// Cookies the page fetch sets are not ours to keep: the handshake must
	// leave the session exactly as the caller configured it.
	backup := s.Cookies()
	lang := s.language
	h := http.Header{}
	h.Set("Accept-Language", lang+","+strings.SplitN(lang, "-", 2)[0]+";q=0.9")
	h.Set("Cache-Control", "no-cache")
	h.Set("Referer", "https://"+api.Domain)
	h.Set("User-Agent", s.userAgent)
	err := s.tx.Init(ctx, s, h)
	s.RestoreCookies(backup)
	return err
}

// request makes one attempt at an API call: transaction id, cookies, JSON
// decoding and error mapping. The decoded body is a map / slice tree (see
// internal/jsonx), or a string when the body is not JSON. Request wraps it
// with the retry policy.
func (s *Session) request(ctx context.Context, method, rawURL string, o *Call) (any, *Response, error) {
	if o == nil {
		o = &Call{}
	}
	if err := s.EnsureTransaction(ctx); err != nil {
		return nil, nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	if len(o.Query) > 0 {
		q := u.Query()
		for k, vs := range o.Query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}
	var header http.Header
	if o.Header != nil {
		header = o.Header.Clone()
	} else {
		header = s.Headers()
	}
	var body []byte
	switch {
	case o.JSON != nil:
		if body, err = json.Marshal(o.JSON); err != nil {
			return nil, nil, err
		}
		if header.Get("Content-Type") == "" {
			header.Set("Content-Type", "application/json")
		}
	case o.Form != nil:
		body = []byte(o.Form.Encode())
		if header.Get("Content-Type") == "" {
			header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	case o.Body != nil:
		body = o.Body
		if o.ContentType != "" {
			header.Set("Content-Type", o.ContentType)
		}
	}
	tid, err := s.tx.Generate(method, u.Path)
	if err != nil {
		return nil, nil, err
	}
	header.Set("X-Client-Transaction-Id", tid)

	resp, err := s.Send(ctx, method, u.String(), header, body, false)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	s.lastHeader = resp.Header
	s.mu.Unlock()

	var data any
	if data, err = jsonx.Decode(resp.Body); err != nil {
		data = string(resp.Body)
	}

	if !s.guest {
		// X returns `"errors": []` during partial outages, and now and then
		// a non-object entry, hence the defensive reads.
		if first := jsonx.Map(data, "errors", 0); first != nil {
			code := int(jsonx.Int(first, "code"))
			msg := jsonx.Str(first, "message")
			// X reuses code 37 for plain authorisation refusals, so the
			// message has to agree before reporting a suspension.
			if (code == 37 || code == 64) && strings.Contains(strings.ToLower(msg), "suspend") {
				return data, resp, &APIError{Kind: ErrAccountSuspended, StatusCode: resp.StatusCode, Code: code, Message: msg, Header: resp.Header}
			}
			if code == 326 {
				return data, resp, &APIError{Kind: ErrAccountLocked, StatusCode: resp.StatusCode, Code: code, Header: resp.Header,
					Message: "your account is locked; visit https://" + api.Domain + "/account/access to unlock it"}
			}
		}
	}

	if resp.StatusCode >= 400 && !o.NoRaise {
		apiErr := &APIError{
			Kind:       StatusKind(resp.StatusCode),
			StatusCode: resp.StatusCode,
			Code:       int(jsonx.Int(data, "errors", 0, "code")),
			Message:    Truncate(string(resp.Body), 2000),
			Header:     resp.Header,
		}
		if kind, ok := CodeKind(apiErr.Code, apiErr.Kind); ok {
			apiErr.Kind = kind
		}
		if resp.StatusCode == 429 && !s.guest && !o.noUserState && s.userState(ctx) == "suspended" {
			apiErr.Kind = ErrAccountSuspended
		}
		return data, resp, apiErr
	}
	return data, resp, nil
}

func (s *Session) Get(ctx context.Context, rawURL string, o *Call) (any, *Response, error) {
	return s.Request(ctx, http.MethodGet, rawURL, o)
}

func (s *Session) Post(ctx context.Context, rawURL string, o *Call) (any, *Response, error) {
	return s.Request(ctx, http.MethodPost, rawURL, o)
}

// userState asks X whether the account is "normal", "bounced" or
// "suspended". Any failure reads as "normal": the caller is already
// reporting a 429 and must not have it masked.
func (s *Session) userState(ctx context.Context) string {
	data, _, err := s.Get(ctx, api.V11UserState, &Call{noUserState: true})
	if err != nil {
		return "normal"
	}
	return jsonx.FirstNonEmpty(jsonx.Str(data, "userState"), "normal")
}

// download fetches a binary (media, stream) following redirects.
func (s *Session) Download(ctx context.Context, rawURL string) ([]byte, error) {
	if s == nil {
		return nil, errors.New("twitg0: this object is not attached to a client")
	}
	h := http.Header{}
	h.Set("User-Agent", s.userAgent)
	resp, err := s.Send(ctx, http.MethodGet, rawURL, h, nil, true)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{Kind: ErrNotFound, StatusCode: resp.StatusCode, Message: "unavailable at " + rawURL, Header: resp.Header}
	}
	return resp.Body, nil
}

// RateLimitRemaining is the number of requests left in the current window,
// as reported by the last response. ok is false when X did not say.
func (s *Session) RateLimitRemaining() (n int, ok bool) {
	return s.rateHeader("x-rate-limit-remaining")
}

// RateLimitReset is the unix time at which the current window resets, as
// reported by the last response.
func (s *Session) RateLimitReset() (unix int, ok bool) {
	return s.rateHeader("x-rate-limit-reset")
}

func (s *Session) rateHeader(name string) (int, bool) {
	s.mu.Lock()
	h := s.lastHeader
	s.mu.Unlock()
	if h == nil || h.Get(name) == "" {
		return 0, false
	}
	n, ok := jsonx.LookupInt(map[string]any{"v": h.Get(name)}, "v")
	return int(n), ok
}

// RefreshTransaction forces the x-client-transaction-id handshake to run
// again on the next request. The keys behind that header come from an app
// bundle X rotates every few days; a long-running process that starts
// seeing sporadic 404s should call this.
func (s *Session) RefreshTransaction() { s.tx.Reset() }

// --- GraphQL plumbing ---

// Vars is a JSON object literal: GraphQL variables, features, bodies.
type Vars = map[string]any

func MustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only ever called with literals built in this package
	}
	return string(b)
}

// GQLGet sends a GraphQL query: variables / features (and any extra
// top-level params) are JSON-encoded into the query string.
func (s *Session) GQLGet(ctx context.Context, endpoint string, variables, feats Vars, extra Vars) (any, *Response, error) {
	q := url.Values{}
	q.Set("variables", MustJSON(variables))
	if feats != nil {
		q.Set("features", MustJSON(feats))
	}
	for k, v := range extra {
		switch x := v.(type) {
		case string:
			q.Set(k, x)
		default:
			q.Set(k, MustJSON(x))
		}
	}
	return s.Get(ctx, endpoint, &Call{Query: q})
}

// GQLPost sends a GraphQL mutation. The query id is the second-to-last
// path segment of the endpoint URL.
func (s *Session) GQLPost(ctx context.Context, endpoint string, variables, feats Vars, extra Vars) (any, *Response, error) {
	parts := strings.Split(endpoint, "/")
	body := Vars{"variables": variables, "queryId": parts[len(parts)-2]}
	if feats != nil {
		body["features"] = feats
	}
	for k, v := range extra {
		body[k] = v
	}
	return s.Post(ctx, endpoint, &Call{JSON: body})
}

func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// merge returns a new map holding base overlaid with each of more.
func Merge(base Vars, more ...Vars) Vars {
	out := make(Vars, len(base))
	for k, v := range base {
		out[k] = v
	}
	for _, m := range more {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// TransactionID is the x-client-transaction-id for a request; call
// EnsureTransaction first.
func (s *Session) TransactionID(method, path string) (string, error) {
	return s.tx.Generate(method, path)
}

// StreamDoer is the transport for a long-lived streaming request.
// http.Client.Timeout covers reading the body, so a caller-supplied
// *http.Client that sets one would cut the stream; the stream gets a copy
// without it (sharing the transport and its connections). Any other Doer is
// used as is.
func (s *Session) StreamDoer() Doer {
	d := s.Transport()
	if hc, ok := d.(*http.Client); ok && hc.Timeout != 0 {
		clone := *hc
		clone.Timeout = 0
		return &clone
	}
	return d
}
