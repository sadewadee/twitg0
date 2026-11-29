package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

// apiServer runs the REST bridge over c and returns its base URL.
func apiServer(t *testing.T, c *twitg0.Client, token string) string {
	t.Helper()
	pool := twitg0.NewPool()
	pool.Add("test", c)
	return poolServer(t, pool, token)
}

func poolServer(t *testing.T, pool *twitg0.Pool, token string) string {
	t.Helper()
	s := &server{pool: pool, timeout: 10 * time.Second, token: token}
	srv := httptest.NewServer(s.routes())
	t.Cleanup(srv.Close)
	return srv.URL
}

type apiResponse struct {
	status int
	header http.Header
	body   map[string]any
	text   string
}

func get(t *testing.T, url string, header ...string) apiResponse {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	out := apiResponse{status: resp.StatusCode, header: resp.Header, text: string(b)}
	json.Unmarshal(b, &out.body)
	return out
}

func errorCode(r apiResponse) string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func activatedGuest(t *testing.T) (*twitg0.Client, *fakex.X) {
	t.Helper()
	c, fx := fakex.NewGuestClient(t)
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	if err := c.Activate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, fx
}

func TestServeUser(t *testing.T) {
	c, fx := activatedGuest(t)
	base := apiServer(t, c, "")
	fx.On("UserByScreenName", fakex.UserJSON)

	r := get(t, base+"/v1/users/@gopher")
	if r.status != 200 || r.body["id"] != "42" || r.body["screen_name"] != "gopher" || r.body["followers_count"] != float64(7) {
		t.Fatalf("%d %s", r.status, r.text)
	}
	if r.body["created_at"] != "2010-02-11T18:04:38Z" || r.body["raw"] != nil {
		t.Errorf("created_at / raw: %s", r.text)
	}
	if v := fx.Last("UserByScreenName").Query["variables"]; !strings.Contains(v, `"screen_name":"gopher"`) {
		t.Errorf("the @ must be dropped: %s", v)
	}
	if r := get(t, base+"/v1/users/gopher?raw=true"); r.body["raw"] == nil {
		t.Errorf("raw=true must include the payload: %s", r.text)
	}

	fx.On("UserByScreenName", `{"data":{}}`)
	if r := get(t, base+"/v1/users/nobody"); r.status != 404 || errorCode(r) != "not_found" {
		t.Errorf("missing user: %d %s", r.status, r.text)
	}
}

func TestServeTweetAndTimeline(t *testing.T) {
	c, fx := activatedGuest(t)
	base := apiServer(t, c, "")
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":`+fakex.TweetReadResultJSON("20", "12")+`}}}`)

	r := get(t, base+"/v1/tweets/20")
	author, _ := r.body["author"].(map[string]any)
	if r.status != 200 || r.body["text"] != "text 20" || author["screen_name"] != "user12" || !strings.HasSuffix(r.body["url"].(string), "/status/20") {
		t.Fatalf("%d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/tweets/abc"); r.status != 400 || errorCode(r) != "bad_request" {
		t.Errorf("non-numeric id: %d %s", r.status, r.text)
	}

	fx.On("UserByScreenName", fakex.UserJSON)
	fx.On("/UserTweets?", `{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "42", "Tweet"))+`,`+
		fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "42", "Tweet"))+`,`+
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")+`]}]}}}}}}`)
	r = get(t, base+"/v1/users/gopher/tweets?count=1")
	items, _ := r.body["items"].([]any)
	// X sent two; count is a hint and the cursor points past both, so both
	// must reach the caller.
	if r.status != 200 || len(items) != 2 || r.body["next_cursor"] != "BOTTOM" {
		t.Fatalf("%d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/users/gopher/tweets?count=500"); r.status != 400 {
		t.Errorf("count out of range: %d %s", r.status, r.text)
	}
}

func TestServeSearch(t *testing.T) {
	guest, _ := activatedGuest(t)
	if r := get(t, apiServer(t, guest, "")+"/v1/search/tweets?q=go"); r.status != 403 || errorCode(r) != "login_required" {
		t.Errorf("guest search: %d %s", r.status, r.text)
	}

	c, fx := fakex.NewClient(t)
	base := apiServer(t, c, "")
	fx.On("SearchTimeline", `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")+`]}]}}}}}`)
	r := get(t, base+"/v1/search/tweets?q=go+lang&product=top&cursor=CUR")
	if items, _ := r.body["items"].([]any); r.status != 200 || len(items) != 1 {
		t.Fatalf("%d %s", r.status, r.text)
	}
	v := fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if v["rawQuery"] != "go lang" || v["product"] != "Top" || v["cursor"] != "CUR" {
		t.Errorf("variables = %v", v)
	}
	for _, bad := range []string{"/v1/search/tweets", "/v1/search/tweets?q=x&product=nope", "/v1/search/users?q=x&count=0"} {
		if r := get(t, base+bad); r.status != 400 {
			t.Errorf("%s: %d %s", bad, r.status, r.text)
		}
	}

	fx.OnStatus("SearchTimeline", 429, `{"errors":[{"code":88,"message":"Rate limit exceeded"}]}`)
	fx.On("user_state.json", `{"userState":"normal"}`)
	if r := get(t, base+"/v1/search/tweets?q=go"); r.status != 429 || errorCode(r) != "rate_limited" {
		t.Errorf("rate limit: %d %s", r.status, r.text)
	}
}

func TestServeErrorKinds(t *testing.T) {
	c, fx := activatedGuest(t)
	base := apiServer(t, c, "")
	fx.OnStatus("UserByScreenName", 403, `{"errors":[{"code":226,"message":"automated"}]}`)
	if r := get(t, base+"/v1/users/gopher"); r.status != 429 || errorCode(r) != "action_blocked" {
		t.Errorf("automated: %d %s", r.status, r.text)
	}
	// The account now rests, so the next call finds none available.
	if r := get(t, base+"/v1/users/gopher"); r.status != 429 {
		t.Errorf("resting pool: %d %s", r.status, r.text)
	}

	c2, fx2 := activatedGuest(t)
	fx2.OnStatus("UserByScreenName", 403, `{"errors":[{"code":179,"message":"protected"}]}`)
	if r := get(t, apiServer(t, c2, "")+"/v1/users/gopher"); r.status != 403 || errorCode(r) != "forbidden" {
		t.Errorf("protected: %d %s", r.status, r.text)
	}
}

func TestServeRotatesAccounts(t *testing.T) {
	limited, fxL := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{}))
	fxL.On("user_state.json", `{"userState":"normal"}`)
	fxL.OnStatus("UserByScreenName", 429, `{"errors":[{"code":88,"message":"Rate limit exceeded"}]}`)
	ok, fxO := fakex.NewClient(t)
	fxO.On("UserByScreenName", fakex.UserJSON)
	pool := twitg0.NewPool()
	pool.Add("limited", limited)
	pool.Add("ok", ok)
	base := poolServer(t, pool, "")

	for range 2 {
		if r := get(t, base+"/v1/users/gopher"); r.status != 200 {
			t.Fatalf("%d %s", r.status, r.text)
		}
	}
	if fxL.Count("UserByScreenName") != 1 || fxO.Count("UserByScreenName") != 2 {
		t.Errorf("calls: limited %d, ok %d", fxL.Count("UserByScreenName"), fxO.Count("UserByScreenName"))
	}
	h := get(t, base+"/healthz")
	accounts, _ := h.body["accounts"].([]any)
	first, _ := accounts[0].(map[string]any)
	if h.body["status"] != "ok" || len(accounts) != 2 || first["name"] != "limited" || first["paused_until"] == nil {
		t.Errorf("healthz: %s", h.text)
	}
}

func TestServeToken(t *testing.T) {
	c, fx := activatedGuest(t)
	base := apiServer(t, c, "s3cret")
	fx.On("UserByScreenName", fakex.UserJSON)

	if r := get(t, base+"/v1/users/gopher"); r.status != 401 || r.header.Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d %s", r.status, r.text)
	}
	if r := get(t, base+"/v1/users/gopher", "Authorization", "Bearer wrong"); r.status != 401 {
		t.Errorf("wrong token: %d", r.status)
	}
	if r := get(t, base+"/v1/users/gopher", "Authorization", "Bearer s3cret"); r.status != 200 {
		t.Errorf("right token: %d %s", r.status, r.text)
	}
	// The docs stay readable without the token.
	for _, path := range []string{"/docs", "/openapi.yaml", "/healthz"} {
		if r := get(t, base+path); r.status != 200 {
			t.Errorf("%s: %d", path, r.status)
		}
	}
}

func TestServeReactivatesExpiredGuest(t *testing.T) {
	c, fx := activatedGuest(t)
	base := apiServer(t, c, "")
	var calls atomic.Int32
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) {
		if calls.Add(1) == 1 {
			return 403, `{"errors":[{"code":239,"message":"Bad guest token"}]}`
		}
		return 200, fakex.UserJSON
	})
	fx.On("guest/activate.json", `{"guest_token":"g2"}`)

	r := get(t, base+"/v1/users/gopher")
	if r.status != 200 || c.GuestToken() != "g2" || calls.Load() != 2 {
		t.Fatalf("%d %s, token %q, %d calls", r.status, r.text, c.GuestToken(), calls.Load())
	}
	if fx.Last("UserByScreenName").Header.Get("X-Guest-Token") != "g2" {
		t.Error("the retry must carry the new guest token")
	}
}

func TestServeDocs(t *testing.T) {
	c, _ := activatedGuest(t)
	base := apiServer(t, c, "")
	if r := get(t, base+"/docs"); !strings.Contains(r.text, "swagger-ui-dist@"+swaggerUIVersion) || !strings.Contains(r.text, `url: "/openapi.yaml"`) {
		t.Errorf("docs page: %s", r.text)
	}
	if r := get(t, base+"/openapi.yaml"); !strings.HasPrefix(r.text, "openapi: 3.") || !strings.Contains(r.header.Get("Content-Type"), "yaml") {
		t.Errorf("spec: %q %v", r.text[:min(40, len(r.text))], r.header)
	}
}

// TestSpecCoversRoutes keeps openapi.yaml and the routes in step: every
// route is documented and every documented path is served.
func TestSpecCoversRoutes(t *testing.T) {
	spec := string(openapiSpec)
	var documented []string
	var path string
	for _, line := range strings.Split(spec, "\n") {
		if m := regexp.MustCompile(`^  (/\S+):$`).FindStringSubmatch(line); m != nil {
			path = m[1]
			continue
		}
		if m := regexp.MustCompile(`^    (get|post|put|patch|delete):$`).FindStringSubmatch(line); m != nil && path != "" {
			documented = append(documented, strings.ToUpper(m[1])+" "+path)
		}
	}
	served := append([]string(nil), apiRoutes...)
	sort.Strings(documented)
	sort.Strings(served)
	if strings.Join(documented, "\n") != strings.Join(served, "\n") {
		t.Errorf("openapi.yaml documents\n  %s\nbut the server serves\n  %s",
			strings.Join(documented, "\n  "), strings.Join(served, "\n  "))
	}
	for _, code := range []string{"bad_request", "unauthorized", "login_required", "forbidden", "not_found", "rate_limited", "action_blocked", "upstream_error", "session_unusable", "timeout"} {
		if !strings.Contains(spec, code) {
			t.Errorf("error code %q is not documented", code)
		}
	}
}
