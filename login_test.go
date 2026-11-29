package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1 secret "12345678901234567890". The RFC lists
// 8 digits; the 6-digit code is the last 6 of them.
func TestTOTPRFC6238(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for unix, want := range map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	} {
		got, err := totpCode(secret, time.Unix(unix, 0))
		if err != nil || got != want {
			t.Errorf("t=%d: got %q, %v; want %q", unix, got, err, want)
		}
	}
	// pyotp accepts lower case and a missing padding.
	got, err := totpCode(strings.ToLower(strings.TrimRight(secret, "=")), time.Unix(59, 0))
	if err != nil || got != "287082" {
		t.Errorf("lower case: %q, %v", got, err)
	}
	if _, err := totpCode("not base32!", time.Unix(59, 0)); err == nil {
		t.Error("want an error for an invalid secret")
	}
}

// doerFunc adapts a function to Doer.
type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestLoginRetiredWhenHandshakeFails(t *testing.T) {
	var urls []string
	c, err := New(WithHTTPClient(doerFunc(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.Method+" "+r.URL.String())
		return &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("denied")), Request: r}, nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "stale"})
	_, err = c.Login(context.Background(), LoginOptions{AuthInfo1: "u", Password: "p"})
	if !errors.Is(err, ErrLoginRetired) || !errors.Is(err, ErrClientTransaction) {
		t.Fatalf("want ErrLoginRetired caused by the handshake, got %v", err)
	}
	if !strings.Contains(err.Error(), "LoginFlow is currently not accessible") {
		t.Errorf("message lacks the explanation: %v", err)
	}
	// Python clears the cookies first, then the very first request is the
	// handshake's page fetch; nothing is sent to the API.
	if len(urls) == 0 || urls[0] != "GET https://x.com" {
		t.Errorf("requests: %v", urls)
	}
	for _, u := range urls {
		if strings.Contains(u, "onboarding") || strings.Contains(u, "guest") {
			t.Errorf("API request sent after a failed handshake: %s", u)
		}
	}
	if len(c.Cookies()) != 0 {
		t.Errorf("cookies were not cleared: %v", c.Cookies())
	}
}

func TestLoginCookiesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{"auth_token":"a","ct0":"b"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, fx := newTestClient(t)
	resp, err := c.Login(context.Background(), LoginOptions{CookiesFile: path})
	if err != nil || resp != nil {
		t.Fatalf("got %v, %v", resp, err)
	}
	if c.Cookies()["auth_token"] != "a" || len(fx.calls) != 0 {
		t.Errorf("cookies %v, calls %d", c.Cookies(), len(fx.calls))
	}
}

func subtaskResp(token string, ids ...string) string {
	var st []any
	for _, id := range ids {
		st = append(st, map[string]any{"subtask_id": id, "enter_text": map[string]any{
			"secondary_text": map[string]any{"text": "prompt for " + id}}})
	}
	b, _ := json.Marshal(map[string]any{"flow_token": token, "subtasks": st})
	return string(b)
}

// loginFake scripts the onboarding endpoint: answers[i] is the reply to the
// i-th task.json call.
func loginFake(t *testing.T, answers ...string) (*Client, *fakeX) {
	c, fx := newTestClient(t)
	fx.on("guest/activate", `{"guest_token":"G1"}`)
	fx.on("sso_init", `{}`)
	fx.on("js_inst", `function x(){}`)
	n := 0
	fx.onFunc("task.json", func(fakeCall) (int, string) {
		if n >= len(answers) {
			t.Errorf("unexpected extra task.json call %d", n+1)
			return 500, `{}`
		}
		n++
		return 200, answers[n-1]
	})
	c.session.unlockConfig().uiMetrics = func(context.Context, string) (string, error) { return "METRICS", nil }
	return c, fx
}

func taskBody(t *testing.T, call fakeCall) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(call.Body), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLoginRequestSequence(t *testing.T) {
	user := `{"flow_token":"T9","subtasks":[{"subtask_id":"OpenAccount","open_account":{"user":{"id_str":"4242"}}}]}`
	c, fx := loginFake(t,
		subtaskResp("T1", "LoginJsInstrumentationSubtask"),
		subtaskResp("T2", "LoginEnterUserIdentifierSSO"),
		subtaskResp("T3", "LoginEnterAlternateIdentifierSubtask"),
		subtaskResp("T4", "LoginEnterPassword"),
		subtaskResp("T5", "LoginAcid"),
		subtaskResp("T6", "LoginTwoFactorAuthChallenge"),
		subtaskResp("T7", "AccountDuplicationCheck"),
		user,
	)
	var prompts []string
	resp, err := c.Login(context.Background(), LoginOptions{
		AuthInfo1: "alice", AuthInfo2: "a@example.com", Password: "pw",
		TOTPSecret: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		CodeCallback: func(_ context.Context, p string) (string, error) {
			prompts = append(prompts, p)
			return "123456", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if id := getStr(resp, "subtasks", 0, "open_account", "user", "id_str"); id != "4242" {
		t.Fatalf("response: %v", resp)
	}
	if uid, _ := c.UserID(context.Background()); uid != "4242" {
		t.Errorf("user id = %q", uid)
	}
	if len(prompts) != 1 || prompts[0] != "prompt for LoginAcid" {
		t.Errorf("prompts: %v", prompts)
	}

	// Order of requests (the handshake fetches are not recorded).
	var order []string
	for _, call := range fx.calls {
		order = append(order, call.Method+" "+strings.SplitN(call.URL, "?", 2)[0])
	}
	want := []string{
		"POST " + v11GuestActivate,
		"POST " + v11OnboardingTask,
		"POST " + v11OnboardingSsoInit,
		"GET https://twitter.com/i/js_inst",
	}
	for range 7 {
		want = append(want, "POST "+v11OnboardingTask)
	}
	if strings.Join(order, "\n") != strings.Join(want, "\n") {
		t.Fatalf("order:\n%s\nwant:\n%s", strings.Join(order, "\n"), strings.Join(want, "\n"))
	}

	// guest/activate: base headers minus the two the guest must not send, empty body.
	g := fx.calls[0]
	if g.Body != "" || g.Header.Get("X-Twitter-Active-User") != "" || g.Header.Get("X-Twitter-Auth-Type") != "" ||
		g.Header.Get("Authorization") != "Bearer "+Token || g.Header.Get("X-Csrf-Token") != "" {
		t.Errorf("guest/activate: %+v", g)
	}

	// First task call: flow_name in the query, empty inputs, no flow token.
	first := fx.calls[1]
	b := taskBody(t, first)
	if first.Query["flow_name"] != "login" || first.Header.Get("X-Guest-Token") != "G1" {
		t.Errorf("first call: %+v", first)
	}
	if _, has := b["flow_token"]; has || len(b["subtask_inputs"].([]any)) != 0 {
		t.Errorf("first body: %v", b)
	}
	if getStr(b, "input_flow_data", "flow_context", "start_location", "location") != "splash_screen" ||
		getInt(b, "subtask_versions", "enter_password") != 5 || getInt(b, "subtask_versions", "web_modal") != 1 ||
		len(b["subtask_versions"].(map[string]any)) != 41 {
		t.Errorf("first body: %v", b)
	}

	sso := fx.calls[2]
	if sso.Body != `{"provider":"apple"}` || sso.Header.Get("X-Guest-Token") != "G1" || sso.Header.Get("X-Twitter-Active-User") != "" {
		t.Errorf("sso_init: %+v", sso)
	}

	// The subtask posts: flow token chained, one input each.
	type step struct{ token, id, key string }
	for i, w := range []step{
		{"T1", "LoginJsInstrumentationSubtask", "js_instrumentation"},
		{"T2", "LoginEnterUserIdentifierSSO", "settings_list"},
		{"T3", "LoginEnterAlternateIdentifierSubtask", "enter_text"},
		{"T4", "LoginEnterPassword", "enter_password"},
		{"T5", "LoginAcid", "enter_text"},
		{"T6", "LoginTwoFactorAuthChallenge", "enter_text"},
		{"T7", "AccountDuplicationCheck", "check_logged_in_account"},
	} {
		call := fx.calls[4+i]
		b := taskBody(t, call)
		in := getMap(b, "subtask_inputs", 0)
		if b["flow_token"] != w.token || in["subtask_id"] != w.id || in[w.key] == nil || len(b["subtask_inputs"].([]any)) != 1 || len(call.Query) != 0 {
			t.Errorf("step %d: %s", i, call.Body)
		}
		if call.Header.Get("X-Guest-Token") != "G1" || call.Header.Get("Authorization") != "Bearer "+Token {
			t.Errorf("step %d headers: %v", i, call.Header)
		}
	}
	js := getMap(taskBody(t, fx.calls[4]), "subtask_inputs", 0, "js_instrumentation")
	if js["response"] != "METRICS" || js["link"] != "next_link" {
		t.Errorf("js: %v", js)
	}
	if getStr(taskBody(t, fx.calls[5]), "subtask_inputs", 0, "settings_list", "setting_responses", 0, "response_data", "text_data", "result") != "alice" {
		t.Errorf("identifier: %s", fx.calls[5].Body)
	}
	if getStr(taskBody(t, fx.calls[6]), "subtask_inputs", 0, "enter_text", "text") != "a@example.com" {
		t.Errorf("alternate: %s", fx.calls[6].Body)
	}
	if getStr(taskBody(t, fx.calls[7]), "subtask_inputs", 0, "enter_password", "password") != "pw" {
		t.Errorf("password: %s", fx.calls[7].Body)
	}
	if getStr(taskBody(t, fx.calls[8]), "subtask_inputs", 0, "enter_text", "text") != "123456" {
		t.Errorf("acid: %s", fx.calls[8].Body)
	}
	code := getStr(taskBody(t, fx.calls[9]), "subtask_inputs", 0, "enter_text", "text")
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Errorf("totp: %q", code)
	}
}

func TestLoginDisabledUIMetricsAndDenied(t *testing.T) {
	deny := `{"flow_token":"T","subtasks":[{"subtask_id":"DenyLoginSubtask","cta":{"secondary_text":{"text":"nope"}}}]}`
	c, fx := loginFake(t,
		subtaskResp("T1", "LoginJsInstrumentationSubtask"),
		subtaskResp("T2", "LoginEnterUserIdentifierSSO"),
		deny,
	)
	_, err := c.Login(context.Background(), LoginOptions{AuthInfo1: "u", Password: "p", DisableUIMetrics: true})
	var api *APIError
	if !errors.As(err, &api) || !errors.Is(err, ErrTwitter) || api.Message != "nope" {
		t.Fatalf("want the denial, got %v", err)
	}
	if fx.count("js_inst") != 0 {
		t.Error("ui_metrics fetched although disabled")
	}
	js := getMap(taskBody(t, fx.calls[3]), "subtask_inputs", 0, "js_instrumentation")
	if js["response"] != "" {
		t.Errorf("js: %v", js)
	}
}

func TestLoginCodeNeededWithoutCallback(t *testing.T) {
	c, _ := loginFake(t,
		subtaskResp("T1", "LoginJsInstrumentationSubtask"),
		subtaskResp("T2", "LoginEnterUserIdentifierSSO"),
		subtaskResp("T3", "LoginEnterPassword"),
		subtaskResp("T4", "LoginTwoFactorAuthChallenge"),
	)
	_, err := c.Login(context.Background(), LoginOptions{AuthInfo1: "u", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "CodeCallback") {
		t.Fatalf("got %v", err)
	}
}

func TestLoginNoAccountReturned(t *testing.T) {
	c, _ := loginFake(t,
		subtaskResp("T1", "LoginJsInstrumentationSubtask"),
		subtaskResp("T2", "LoginEnterUserIdentifierSSO"),
		subtaskResp("T3", "LoginEnterPassword"),
		subtaskResp("T4", "SomethingElse"),
	)
	_, err := c.Login(context.Background(), LoginOptions{AuthInfo1: "u", Password: "p"})
	if !errors.Is(err, ErrTwitter) || !strings.Contains(err.Error(), "SomethingElse") {
		t.Fatalf("got %v", err)
	}
}
