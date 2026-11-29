package twitg0

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const (
	startPage = `<html><body><form>
 <input type="hidden" name="authenticity_token" value="AT1">
 <input type="hidden" name="assignment_token" value="AS1">
 <input type="submit" value="Start"></form></body></html>`
	// Like X's page: the same token twice, the first one counts; the
	// blob sits in the iframe source after data=.
	captchaPage = `<html><body><form>
 <input name="authenticity_token" value="AT2"><input name="assignment_token" value="AS2">
 <input id="verification_string" name="verification_string">
 <input name="authenticity_token" value="IGNORED"></form>
 <iframe id="arkose_iframe" src="https://x.com/i/arkose?foo=1&amp;data=BLOB%2Bxyz"></iframe></body></html>`
	finishPage = `<html><body><input name="authenticity_token" value="AT3"><input name="assignment_token" value="AS3">
 <input type="submit" value="Continue to X"></body></html>`
)

func TestParseUnlockHTML(t *testing.T) {
	p := parseUnlockHTML([]byte(captchaPage))
	if p.authenticityToken != "AT2" || !p.hasAuthenticityToken || p.assignmentToken != "AS2" || !p.needsUnlock ||
		p.blob != "BLOB%2Bxyz" || p.startButton || p.finishButton || p.deleteButton {
		t.Errorf("captcha page: %+v", p)
	}
	if p := parseUnlockHTML([]byte(startPage)); !p.startButton || p.blob != "" || p.needsUnlock {
		t.Errorf("start page: %+v", p)
	}
	if p := parseUnlockHTML([]byte(finishPage)); !p.finishButton || p.authenticityToken != "AT3" {
		t.Errorf("finish page: %+v", p)
	}
	if p := parseUnlockHTML([]byte(`<input type=submit value="Delete">`)); !p.deleteButton || p.hasAuthenticityToken {
		t.Errorf("delete page: %+v", p)
	}
	// An input without a value is "no token" (Python: .get('value') is None).
	if p := parseUnlockHTML([]byte(`<input name="authenticity_token">`)); p.hasAuthenticityToken {
		t.Errorf("valueless token: %+v", p)
	}
	if p := parseUnlockHTML(nil); p != (unlockHTML{}) {
		t.Errorf("empty page: %+v", p)
	}
}

type fakeSolver struct {
	attempts   int
	results    []error // one per call; nil -> a token
	challenges []CaptchaChallenge
}

func (f *fakeSolver) MaxAttempts() int { return f.attempts }
func (f *fakeSolver) SolveFunCaptcha(_ context.Context, ch CaptchaChallenge) (string, error) {
	f.challenges = append(f.challenges, ch)
	if err := f.results[len(f.challenges)-1]; err != nil {
		return "", err
	}
	return "TOKEN", nil
}

// redirectingX adds the Location header X sets once the account is free:
// to the POST answered with the body "ok".
type redirectingX struct{ fx *fakeX }

func (r redirectingX) Do(req *http.Request) (*http.Response, error) {
	resp, err := r.fx.Do(req)
	if err != nil || req.Method != "POST" {
		return resp, err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if string(body) == "ok" {
		resp.Header.Set("Location", "/home")
	}
	return resp, nil
}

func unlockClient(t *testing.T, solver CaptchaSolver) (*Client, *fakeX) {
	t.Helper()
	fx := &fakeX{t: t}
	c, err := New(WithHTTPClient(redirectingX{fx}), WithProxy("http://proxy.example:8080"), WithCaptchaSolver(solver),
		WithUIMetrics(func(_ context.Context, script string) (string, error) { return "M(" + script + ")", nil }))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	fx.on("js_inst", "SCRIPT")
	return c, fx
}

func form(t *testing.T, call fakeCall) url.Values {
	t.Helper()
	v, err := url.ParseQuery(call.Body)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUnlockFlow(t *testing.T) {
	solver := &fakeSolver{attempts: 3, results: []error{ErrCaptchaUnsolved, nil}}
	c, fx := unlockClient(t, solver)
	pages := []string{startPage, captchaPage, finishPage, `ok`}
	n := 0
	fx.onFunc("/account/access", func(fakeCall) (int, string) { n++; return 200, pages[n-1] })

	if err := c.Unlock(context.Background()); err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, call := range fx.calls {
		seq = append(seq, call.Method+" "+strings.SplitN(call.URL, "?", 2)[0])
	}
	want := []string{
		"GET https://x.com/account/access",
		"GET https://twitter.com/i/js_inst", // Start button: ui_metrics
		"POST https://x.com/account/access",
		"POST https://x.com/account/access", // the captcha answer
		"GET https://twitter.com/i/js_inst", // finish button: ui_metrics
		"POST https://x.com/account/access",
	}
	// Attempt 1 is unsolved without a request; attempt 2 solves it.
	if strings.Join(seq, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sequence:\n%s", strings.Join(seq, "\n"))
	}

	get := fx.calls[0]
	if get.Header.Get("X-Twitter-Client-Language") != "en-US" || get.Header.Get("Upgrade-Insecure-Requests") != "1" ||
		get.Header.Get("User-Agent") != defaultUserAgent || get.Header.Get("X-Client-Transaction-Id") == "" {
		t.Errorf("GET headers: %v", get.Header)
	}
	if js := fx.calls[1]; js.Header.Get("Authorization") != "" || js.Header.Get("X-Client-Transaction-Id") == "" {
		t.Errorf("js_inst headers: %v", js.Header)
	}
	start := fx.calls[2]
	f := form(t, start)
	if f.Get("authenticity_token") != "AT1" || f.Get("assignment_token") != "AS1" || f.Get("lang") != "en" ||
		f.Get("flow") != "" || f.Get("ui_metrics") != "M(SCRIPT)" || f.Has("verification_string") || len(start.Query) != 0 {
		t.Errorf("start post: %s %v", start.Body, start.Query)
	}
	if start.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || start.Header.Get("Referer") != unlockURL ||
		start.Header.Get("User-Agent") != "" {
		t.Errorf("start post headers: %v", start.Header)
	}

	if len(solver.challenges) != 2 {
		t.Fatalf("solver called %d times", len(solver.challenges))
	}
	ch := solver.challenges[1]
	if ch.SiteKey != unlockSiteKey || ch.Blob != "BLOB%2Bxyz" || ch.UserAgent != defaultUserAgent || ch.Proxy != "http://proxy.example:8080" {
		t.Errorf("challenge: %+v", ch)
	}
	ans := fx.calls[3]
	f = form(t, ans)
	if f.Get("verification_string") != "TOKEN" || f.Get("language_code") != "en" || f.Has("ui_metrics") ||
		f.Get("authenticity_token") != "AT2" || ans.Query["lang"] != "en" {
		t.Errorf("answer post: %s %v", ans.Body, ans.Query)
	}
	fin := form(t, fx.calls[5])
	if fin.Get("authenticity_token") != "AT3" || fin.Get("ui_metrics") != "M(SCRIPT)" || fin.Has("verification_string") {
		t.Errorf("finish post: %s", fx.calls[5].Body)
	}
}

func TestUnlockGivesUp(t *testing.T) {
	solver := &fakeSolver{attempts: 2, results: []error{ErrCaptchaUnsolved, ErrCaptchaUnsolved}}
	c, fx := unlockClient(t, solver)
	fx.on("/account/access", captchaPage)
	err := c.Unlock(context.Background())
	if !errors.Is(err, ErrTwitter) || !strings.Contains(err.Error(), "could not unlock") {
		t.Fatalf("got %v", err)
	}
	if len(solver.challenges) != 2 || fx.count("POST") != 0 {
		t.Errorf("solver %d, posts %d", len(solver.challenges), fx.count("POST"))
	}

	// Any other solver error ends it at once.
	boom := errors.New("boom")
	solver = &fakeSolver{attempts: 5, results: []error{boom}}
	c, fx = unlockClient(t, solver)
	fx.on("/account/access", captchaPage)
	if err := c.Unlock(context.Background()); !errors.Is(err, boom) || len(solver.challenges) != 1 {
		t.Fatalf("got %v after %d calls", err, len(solver.challenges))
	}
}

func TestUnlockNeedsSolverAndMetrics(t *testing.T) {
	c, _ := newTestClient(t)
	if err := c.Unlock(context.Background()); err == nil || !strings.Contains(err.Error(), "solver is not provided") {
		t.Errorf("got %v", err)
	}
	fx := &fakeX{t: t}
	c, err := New(WithHTTPClient(fx), WithCaptchaSolver(&fakeSolver{attempts: 1}))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "t"})
	fx.on("/account/access", startPage)
	fx.on("js_inst", "S")
	if err := c.Unlock(context.Background()); err == nil || !strings.Contains(err.Error(), "WithUIMetrics") {
		t.Errorf("got %v", err)
	}
}

// A request answered with code 326 runs the unlock and is retried once,
// with the cookies it had before the unlock.
func TestAutoUnlockOnLockedAccount(t *testing.T) {
	solver := &fakeSolver{attempts: 1, results: []error{nil}}
	c, fx := unlockClient(t, solver)
	pages := []string{captchaPage, `ok`}
	n := 0
	fx.onFunc("/account/access", func(fakeCall) (int, string) {
		n++
		c.setCookie("stray", "set-during-unlock")
		return 200, pages[n-1]
	})
	calls := 0
	fx.onFunc("UserByScreenName", func(fakeCall) (int, string) {
		if calls++; calls == 1 {
			return 200, `{"errors":[{"code":326,"message":"locked"}]}`
		}
		return 200, userJSON
	})

	u, err := c.GetUserByScreenName(context.Background(), "gopher")
	if err != nil || u.ID != "42" {
		t.Fatalf("user=%+v err=%v", u, err)
	}
	if fx.count("UserByScreenName") != 2 || len(solver.challenges) != 1 {
		t.Fatalf("requests=%d solver calls=%d", fx.count("UserByScreenName"), len(solver.challenges))
	}
	var first, retry fakeCall
	for _, call := range fx.calls {
		if strings.Contains(call.URL, "UserByScreenName") {
			if first.URL == "" {
				first = call
			} else {
				retry = call
			}
		}
	}
	// Both attempts carry an id. That the retry's is minted anew is not
	// asserted: ids differ only by a timestamp in seconds and one random
	// byte, so two fresh ones are equal once in 256 runs.
	if first.Header.Get("X-Client-Transaction-Id") == "" || retry.Header.Get("X-Client-Transaction-Id") == "" {
		t.Error("an attempt went out without a transaction id")
	}
	if strings.Contains(retry.Header.Get("Cookie"), "stray") || c.cookie("stray") != "" {
		t.Errorf("cookies were not restored after the unlock: %q", retry.Header.Get("Cookie"))
	}

	// Without a solver the lock is the caller's to handle.
	plain, pfx := newTestClient(t)
	pfx.on("UserByScreenName", `{"errors":[{"code":326,"message":"locked"}]}`)
	if _, err := plain.GetUserByScreenName(context.Background(), "gopher"); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("want ErrAccountLocked, got %v", err)
	}
}
