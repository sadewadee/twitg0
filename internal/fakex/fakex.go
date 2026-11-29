// Package fakex is an in-memory x.com for tests: it serves the pages the
// transaction handshake needs and canned API responses registered with On.
package fakex

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/sadewadee/twitg0"
)

// X is an in-memory x.com: it serves the pages the transaction
// handshake needs and canned API responses registered with on.
type X struct {
	t      *testing.T
	mu     sync.Mutex
	routes []route
	// calls records every API request (handshake fetches excluded).
	calls []Call
	// encoding, when set, is sent as Content-Encoding on API responses.
	Encoding string
}

type route struct {
	match  string // substring of method + " " + URL
	status int
	body   string
	fn     func(Call) (int, string)
	hfn    func(Call) (int, http.Header, string)
	header http.Header
}

type Call struct {
	Method string
	URL    string
	Header http.Header
	Body   string
	Query  map[string]string // first value of each query parameter
}

// New returns an empty fake x.com.
func New(t *testing.T) *X { return &X{t: t} }

// NewClient returns a logged-in Client wired to a fresh X; opts come after
// the transport.
func NewClient(t *testing.T, opts ...twitg0.Option) (*twitg0.Client, *X) {
	t.Helper()
	fx := New(t)
	c, err := twitg0.New(append([]twitg0.Option{twitg0.WithHTTPClient(fx)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	return c, fx
}

// NewGuestClient returns a guest Client wired to a fresh X. It is not
// activated.
func NewGuestClient(t *testing.T, opts ...twitg0.Option) (*twitg0.Client, *X) {
	t.Helper()
	fx := New(t)
	c, err := twitg0.NewGuest(append([]twitg0.Option{twitg0.WithHTTPClient(fx)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c, fx
}

// Calls returns every API request received so far (handshake fetches
// excluded).
func (f *X) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

// On answers requests whose "METHOD URL" contains match with a JSON body.
// Later registrations win, so a test can override a default.
func (f *X) On(match, body string) { f.OnStatus(match, 200, body) }

func (f *X) OnStatus(match string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]route{{match: match, status: status, body: body}}, f.routes...)
}

// OnResponse answers matching requests with status, body and the extra
// response headers given, e.g. X's x-rate-limit-reset.
func (f *X) OnResponse(match string, status int, header http.Header, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]route{{match: match, status: status, body: body, header: header}}, f.routes...)
}

// OnFunc answers matching requests with whatever fn returns.
func (f *X) OnFunc(match string, fn func(Call) (int, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]route{{match: match, fn: fn}}, f.routes...)
}

// OnResponseFunc answers matching requests with the status, extra
// response headers and body fn returns.
func (f *X) OnResponseFunc(match string, fn func(Call) (int, http.Header, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]route{{match: match, hfn: fn}}, f.routes...)
}

// Last returns the most recent API call whose URL contains match.
func (f *X) Last(match string) Call {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if strings.Contains(f.calls[i].Method+" "+f.calls[i].URL, match) {
			return f.calls[i]
		}
	}
	f.t.Fatalf("no call matching %q", match)
	return Call{}
}

// Count is the number of API requests whose "METHOD URL" contains match.
func (f *X) Count(match string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c.Method+" "+c.URL, match) {
			n++
		}
	}
	return n
}

// HomePage is the x.com home page the transaction handshake parses.
func HomePage() string {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x21, 0x47, 0x9c, 0x05}, 12))
	row := strings.Repeat("C 10 20 30 40 50 60 70 80 90 100 110 ", 16)
	var frames strings.Builder
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&frames, `<svg id="loading-x-anim-%d"><g><path d="M0"></path><path d="M 0 0 0 %s"></path></g></svg>`, i, row)
	}
	return `<html><head><meta name="twitter-site-verification" content="` + key + `"/></head><body>` +
		frames.String() + `<script>e=>e+"."+{,77:"ondemand.s",}[e]+{,77:"abc123"}</script></body></html>`
}

func (f *X) Do(req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	respond := func(status int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	switch {
	case u == "https://x.com":
		return respond(200, HomePage())
	case strings.Contains(u, "ondemand.s."):
		return respond(200, `x=[3],16;y=[7],16;z=[11],16`)
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	call := Call{Method: req.Method, URL: u, Header: req.Header.Clone(), Body: string(body), Query: map[string]string{}}
	for k, v := range req.URL.Query() {
		call.Query[k] = v[0]
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	routes := append([]route(nil), f.routes...)
	encoding := f.Encoding
	f.mu.Unlock()
	if encoding != "" {
		plain := respond
		respond = func(status int, body string) (*http.Response, error) {
			resp, err := plain(status, body)
			resp.Header.Set("Content-Encoding", encoding)
			return resp, err
		}
	}
	for _, r := range routes {
		if strings.Contains(req.Method+" "+u, r.match) {
			if r.fn != nil {
				return respond(r.fn(call))
			}
			status, body, header := r.status, r.body, r.header
			if r.hfn != nil {
				status, header, body = r.hfn(call)
			}
			resp, err := respond(status, body)
			for k, v := range header {
				resp.Header[k] = v
			}
			return resp, err
		}
	}
	f.t.Errorf("X: unexpected request %s %s", req.Method, u)
	return respond(404, `{}`)
}
