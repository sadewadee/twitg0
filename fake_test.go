package twitg0

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// fakeX is an in-memory x.com: it serves the pages the transaction
// handshake needs and canned API responses registered with on.
type fakeX struct {
	t      *testing.T
	mu     sync.Mutex
	routes []fakeRoute
	// calls records every API request (handshake fetches excluded).
	calls []fakeCall
	// encoding, when set, is sent as Content-Encoding on API responses.
	encoding string
}

type fakeRoute struct {
	match  string // substring of method + " " + URL
	status int
	body   string
	fn     func(fakeCall) (int, string)
}

type fakeCall struct {
	Method string
	URL    string
	Header http.Header
	Body   string
	Query  map[string]string // first value of each query parameter
}

// newTestClient returns a Client wired to a fakeX, with cookies set.
func newTestClient(t *testing.T) (*Client, *fakeX) {
	t.Helper()
	fx := &fakeX{t: t}
	c, err := New(WithHTTPClient(fx))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	return c, fx
}

// on answers requests whose "METHOD URL" contains match with a JSON body.
// Later registrations win, so a test can override a default.
func (f *fakeX) on(match, body string) { f.onStatus(match, 200, body) }

func (f *fakeX) onStatus(match string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]fakeRoute{{match: match, status: status, body: body}}, f.routes...)
}

// onFunc answers matching requests with whatever fn returns.
func (f *fakeX) onFunc(match string, fn func(fakeCall) (int, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = append([]fakeRoute{{match: match, fn: fn}}, f.routes...)
}

// last returns the most recent API call whose URL contains match.
func (f *fakeX) last(match string) fakeCall {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if strings.Contains(f.calls[i].Method+" "+f.calls[i].URL, match) {
			return f.calls[i]
		}
	}
	f.t.Fatalf("no call matching %q", match)
	return fakeCall{}
}

func (f *fakeX) count(match string) int {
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

func fakeHomePage() string {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x21, 0x47, 0x9c, 0x05}, 12))
	row := strings.Repeat("C 10 20 30 40 50 60 70 80 90 100 110 ", 16)
	var frames strings.Builder
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&frames, `<svg id="loading-x-anim-%d"><g><path d="M0"></path><path d="M 0 0 0 %s"></path></g></svg>`, i, row)
	}
	return `<html><head><meta name="twitter-site-verification" content="` + key + `"/></head><body>` +
		frames.String() + `<script>e=>e+"."+{,77:"ondemand.s",}[e]+{,77:"abc123"}</script></body></html>`
}

func (f *fakeX) Do(req *http.Request) (*http.Response, error) {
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
		return respond(200, fakeHomePage())
	case strings.Contains(u, "ondemand.s."):
		return respond(200, `x=[3],16;y=[7],16;z=[11],16`)
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	call := fakeCall{Method: req.Method, URL: u, Header: req.Header.Clone(), Body: string(body), Query: map[string]string{}}
	for k, v := range req.URL.Query() {
		call.Query[k] = v[0]
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	routes := append([]fakeRoute(nil), f.routes...)
	encoding := f.encoding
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
			return respond(r.status, r.body)
		}
	}
	f.t.Errorf("fakeX: unexpected request %s %s", req.Method, u)
	return respond(404, `{}`)
}
