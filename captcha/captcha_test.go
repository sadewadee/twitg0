package captcha_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/captcha"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/users"
)

const uiScript = `function zqxwv() { var d=document,b=d.getElementsByTagName("body")[0],e=d.createElement("div");b.appendChild(e);return {rf:{a1:b.children.length},s:"abc"}; }`

func page(fields string) string {
	return `<html><body><form>` +
		`<input type="hidden" name="authenticity_token" value="auth1">` +
		`<input type="hidden" name="assignment_token" value="assign1">` + fields +
		`</form></body></html>`
}

var (
	startPage   = page(`<input type="submit" value="Start">`)
	captchaPage = page(`<input type="hidden" id="verification_string" name="verification_string">` +
		`<iframe id="arkose_iframe" src="https://iframe.arkoselabs.com/fc/?data=BLOB123"></iframe>`)
	finishPage = page(`<input type="submit" value="Continue to X">`)
)

func TestParseUnlockHTML(t *testing.T) {
	h := captcha.ParseUnlockHTML(captchaPage)
	if h.AuthenticityToken != "auth1" || h.AssignmentToken != "assign1" || !h.NeedsUnlock || h.Blob != "BLOB123" {
		t.Fatalf("captcha page: %+v", h)
	}
	if h.StartButton || h.FinishButton || h.DeleteButton {
		t.Fatalf("captcha page has no buttons: %+v", h)
	}
	if h := captcha.ParseUnlockHTML(startPage); !h.StartButton || h.NeedsUnlock || h.Blob != "" {
		t.Fatalf("start page: %+v", h)
	}
	if h := captcha.ParseUnlockHTML(finishPage); !h.FinishButton {
		t.Fatalf("finish page: %+v", h)
	}
	if h := captcha.ParseUnlockHTML(page(`<input type="submit" value="Delete">`)); !h.DeleteButton {
		t.Fatalf("delete page: %+v", h)
	}
	if h := captcha.ParseUnlockHTML("not html at all"); h != (captcha.UnlockHTML{}) {
		t.Fatalf("empty page: %+v", h)
	}
}

// stubSolver answers from a list, one per call.
type stubSolver struct {
	results []captcha.Result
	calls   []string
}

func (s *stubSolver) MaxAttempts() int { return 3 }

func (s *stubSolver) SolveFunCaptcha(_ context.Context, blob, proxy, ua string) (captcha.Result, error) {
	s.calls = append(s.calls, blob)
	r := s.results[0]
	if len(s.results) > 1 {
		s.results = s.results[1:]
	}
	return r, nil
}

// unlockSite serves the access page: Start, then the captcha, then (after
// the token) the finish page, whose submission redirects home.
func unlockSite(fx *fakex.X) {
	fx.On("twitter.com/i/js_inst", uiScript)
	fx.On("GET https://x.com/account/access", startPage)
	fx.OnResponseFunc("POST https://x.com/account/access", func(c fakex.Call) (int, http.Header, string) {
		form, _ := url.ParseQuery(c.Body)
		switch {
		case form.Get("verification_string") != "":
			return 200, nil, finishPage
		case fx.Count("POST https://x.com/account/access") == 1:
			return 200, nil, captchaPage
		default:
			return 302, http.Header{"Location": {"https://x.com/home"}}, ""
		}
	})
}

func TestUnlock(t *testing.T) {
	c, fx := fakex.NewClient(t)
	unlockSite(fx)

	solver := &stubSolver{results: []captcha.Result{{ErrorID: 1}, {Status: "ready", Token: "TOKEN"}}}
	if err := captcha.Unlock(context.Background(), c, solver); err != nil {
		t.Fatal(err)
	}
	if len(solver.calls) != 2 || solver.calls[0] != "BLOB123" {
		t.Fatalf("solver calls: %v", solver.calls)
	}
	var posts []fakex.Call
	for _, call := range fx.Calls() {
		if call.Method == http.MethodPost && strings.Contains(call.URL, "/account/access") {
			posts = append(posts, call)
		}
	}
	if len(posts) != 3 {
		t.Fatalf("want 3 posts (start, captcha, finish), got %d", len(posts))
	}
	start, _ := url.ParseQuery(posts[0].Body)
	if start.Get("authenticity_token") != "auth1" || start.Get("assignment_token") != "assign1" ||
		start.Get("lang") != "en" || !start.Has("flow") || !strings.Contains(start.Get("ui_metrics"), `"s":"abc"`) {
		t.Fatalf("start form: %v", start)
	}
	answer, _ := url.ParseQuery(posts[1].Body)
	if answer.Get("verification_string") != "TOKEN" || answer.Get("language_code") != "en" || answer.Has("ui_metrics") ||
		posts[1].Query["lang"] != "en" {
		t.Fatalf("captcha form: %v query %v", answer, posts[1].Query)
	}
	h := posts[1].Header
	if h.Get("Content-Type") != "application/x-www-form-urlencoded" || h.Get("Upgrade-Insecure-Requests") != "1" ||
		h.Get("Referer") != captcha.URL || h.Get("X-Client-Transaction-Id") == "" {
		t.Fatalf("captcha headers: %v", h)
	}
	if finish, _ := url.ParseQuery(posts[2].Body); !finish.Has("ui_metrics") || finish.Has("verification_string") {
		t.Fatalf("finish form: %v", finish)
	}
	get := fx.Last("GET https://x.com/account/access")
	if get.Header.Get("X-Twitter-Client-Language") != "en-US" || get.Header.Get("User-Agent") == "" {
		t.Fatalf("page headers: %v", get.Header)
	}
}

func TestUnlockGivesUp(t *testing.T) {
	c, fx := fakex.NewClient(t)
	unlockSite(fx)
	fx.On("GET https://x.com/account/access", captchaPage)
	fx.On("POST https://x.com/account/access", captchaPage)
	solver := &stubSolver{results: []captcha.Result{{Status: "ready", Token: "TOKEN"}}}
	err := captcha.Unlock(context.Background(), c, solver)
	if !errors.Is(err, twitg0.ErrTwitter) || !strings.Contains(err.Error(), "Could not unlock") {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
	if len(solver.calls) != 3 {
		t.Fatalf("want 3 attempts, got %d", len(solver.calls))
	}
}

const lockedJSON = `{"errors":[{"code":326,"message":"locked"}]}`
const userJSON = `{"data":{"user":{"result":{"__typename":"User","rest_id":"42","legacy":{"screen_name":"x","name":"X"}}}}}`

func TestAutoUnlock(t *testing.T) {
	ctx := context.Background()
	c, fx := fakex.NewClient(t)

	// No solver: the lock is reported, and Unlock says why it cannot help.
	fx.On("UserByScreenName", lockedJSON)
	if _, err := users.GetByScreenName(ctx, c, "x"); !errors.Is(err, twitg0.ErrAccountLocked) {
		t.Fatalf("want ErrAccountLocked, got %v", err)
	}
	if err := c.Unlock(ctx); !errors.Is(err, twitg0.ErrNoCaptchaSolver) {
		t.Fatalf("want ErrNoCaptchaSolver, got %v", err)
	}

	var unlocked atomic.Bool
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) {
		if unlocked.Load() {
			return 200, userJSON
		}
		return 200, lockedJSON
	})
	fx.On("GET https://x.com/account/access", captchaPage)
	fx.OnResponseFunc("POST https://x.com/account/access", func(fakex.Call) (int, http.Header, string) {
		unlocked.Store(true)
		return 302, http.Header{"Location": {"https://x.com/"}}, ""
	})
	captcha.Use(c, &stubSolver{results: []captcha.Result{{Status: "ready", Token: "T"}}})

	u, err := users.GetByScreenName(ctx, c, "x")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "42" || fx.Count("UserByScreenName") != 3 {
		t.Fatalf("user %q after %d calls", u.ID, fx.Count("UserByScreenName"))
	}
	if c.Cookies()["auth_token"] != "tok" {
		t.Fatalf("cookies not restored: %v", c.Cookies())
	}

	// A lock that survives the unlock is reported, not looped on.
	unlocked.Store(false)
	fx.On("UserByScreenName", lockedJSON)
	if _, err := users.GetByScreenName(ctx, c, "x"); !errors.Is(err, twitg0.ErrAccountLocked) {
		t.Fatalf("want ErrAccountLocked after a failed unlock, got %v", err)
	}

	captcha.Use(c, nil)
	if err := c.Unlock(ctx); !errors.Is(err, twitg0.ErrNoCaptchaSolver) {
		t.Fatalf("Use(nil) should remove the solver, got %v", err)
	}
}

func TestCapsolver(t *testing.T) {
	var polls atomic.Int32
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["clientKey"] != "KEY" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s: %v", r.URL.Path, body)
		}
		switch r.URL.Path {
		case "/createTask":
			created = body["task"].(map[string]any)
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"T1"}`))
		case "/getTaskResult":
			if body["taskId"] != "T1" {
				t.Errorf("taskId %v", body["taskId"])
			}
			if polls.Add(1) < 2 {
				_, _ = w.Write([]byte(`{"errorId":0,"status":"processing"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"token":"SOLVED"}}`))
		}
	}))
	defer srv.Close()

	cs := &captcha.Capsolver{APIKey: "KEY", BaseURL: srv.URL, GetResultInterval: time.Millisecond}
	if cs.MaxAttempts() != 3 {
		t.Fatalf("default attempts %d", cs.MaxAttempts())
	}
	r, err := cs.SolveFunCaptcha(context.Background(), "B", "", "UA")
	if err != nil || r.Token != "SOLVED" || r.Status != "ready" || polls.Load() != 2 {
		t.Fatalf("result %+v err %v polls %d", r, err, polls.Load())
	}
	if created["type"] != "FunCaptchaTaskProxyLess" || created["websitePublicKey"] != captcha.SiteKey ||
		created["websiteURL"] != "https://iframe.arkoselabs.com" || created["data"] != nil {
		t.Fatalf("proxyless task: %v", created)
	}

	polls.Store(0)
	cs.UseBlobData = true
	if _, err := cs.SolveFunCaptcha(context.Background(), "B", "http://p:1", "UA"); err != nil {
		t.Fatal(err)
	}
	if created["type"] != "FunCaptchaTask" || created["proxy"] != "http://p:1" ||
		created["data"] != `{"blob":"B"}` || created["userAgent"] != "UA" {
		t.Fatalf("proxy task: %v", created)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cs.GetResultInterval = time.Hour
	if _, err := cs.SolveFunCaptcha(ctx, "B", "", "UA"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
