package login

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/uimetrics"
)

// A ui_metrics-shaped script: one named function that builds a few
// elements, checks identities with ===, and returns a measurement object.
const uiScript = `/* js_inst */ function zqxwv() { var d=document,b=d.getElementsByTagName("body")[0],e=d.createElement("div");b.appendChild(e);var k=d.createElement("span");e.appendChild(k);var same=(b.lastElementChild===e)&&(k.parentNode===e);e.removeChild(k);return {rf:{a1:e.children.length,a2:b.children.length,a3:same?1:0},s:"abc"}; }`

func TestSolveUIMetrics(t *testing.T) {
	got, err := SolveUIMetrics(uiScript)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		RF map[string]float64 `json:"rf"`
		S  string             `json:"s"`
	}
	if err := json.Unmarshal([]byte(got), &v); err != nil {
		t.Fatalf("%q: %v", got, err)
	}
	if v.S != "abc" || v.RF["a1"] != 0 || v.RF["a2"] != 1 || v.RF["a3"] != 1 {
		t.Errorf("result %s", got)
	}
	if _, err := SolveUIMetrics("no function here"); err == nil {
		t.Error("a script without a function must be refused")
	}
	defer func(d time.Duration) { uimetrics.Timeout = d }(uimetrics.Timeout)
	uimetrics.Timeout = 50 * time.Millisecond
	if _, err := SolveUIMetrics(`function aaaaa() { while (true) {} }`); err == nil {
		t.Error("a script that never ends must be stopped")
	}
}

func TestTOTP(t *testing.T) {
	// RFC 6238 SHA-1 vectors (8-digit values, last six digits).
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // "12345678901234567890"
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		got, err := TOTP(secret, time.Unix(unix, 0))
		if err != nil || got != want {
			t.Errorf("TOTP at %d = %q, %v; want %q", unix, got, err, want)
		}
	}
	if got, _ := TOTP("gezd gnbv gy3t qojq gezd gnbv gy3t qojq", time.Unix(59, 0)); got != "287082" {
		t.Errorf("spaced lower-case secret: %q", got)
	}
	if _, err := TOTP("not base32!", time.Now()); err == nil {
		t.Error("a bad secret must be refused")
	}
}

// onboarding answers the onboarding task endpoint like X's flow did.
func onboarding(t *testing.T, fx *fakex.X, sent *[]map[string]any) {
	t.Helper()
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	fx.On("onboarding/sso_init.json", `{}`)
	fx.On("twitter.com/i/js_inst", uiScript)
	next := map[string]string{
		"":                              "LoginJsInstrumentationSubtask",
		"LoginJsInstrumentationSubtask": "LoginEnterUserIdentifierSSO",
		"LoginEnterUserIdentifierSSO":   "LoginEnterPassword",
		"LoginEnterPassword":            "LoginAcid",
		"LoginAcid":                     "LoginTwoFactorAuthChallenge",
		"LoginTwoFactorAuthChallenge":   "AccountDuplicationCheck",
	}
	fx.OnFunc("onboarding/task.json", func(call fakex.Call) (int, string) {
		var body map[string]any
		json.Unmarshal([]byte(call.Body), &body)
		*sent = append(*sent, body)
		id := ""
		if in, ok := body["subtask_inputs"].([]any); ok && len(in) > 0 {
			id, _ = in[0].(map[string]any)["subtask_id"].(string)
		}
		if id == "AccountDuplicationCheck" {
			return 200, `{"flow_token":"t-end","subtasks":[{"subtask_id":"LoginSuccessSubtask","open_account":{"user":{"id_str":"42"}}}]}`
		}
		return 200, `{"flow_token":"t-` + id + `","subtasks":[{"subtask_id":"` + next[id] + `","cta":{"secondary_text":{"text":"Enter the code we sent"}}}]}`
	})
}

func TestLoginFlow(t *testing.T) {
	c, fx := fakex.NewClient(t)
	var sent []map[string]any
	onboarding(t, fx, &sent)
	var prompts []string
	resp, err := Login(context.Background(), c, Options{
		AuthInfo1: "gopher", Password: "hunter2", TOTPSecret: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		CodeCallback: func(_ context.Context, prompt string) (string, error) {
			prompts = append(prompts, prompt)
			return "123456", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || len(sent) != 7 {
		t.Fatalf("response %v after %d steps", resp, len(sent))
	}
	// The first call names the flow and declares the subtask versions; later
	// ones carry the flow token forward.
	if !strings.Contains(fx.Calls()[0].URL+fx.Last("onboarding/task.json?flow_name").URL, "flow_name=login") || sent[0]["subtask_versions"] == nil {
		t.Errorf("first call: %v", sent[0])
	}
	if sent[2]["flow_token"] != "t-LoginJsInstrumentationSubtask" {
		t.Errorf("flow token not carried: %v", sent[2])
	}
	step := func(i int) map[string]any { return sent[i]["subtask_inputs"].([]any)[0].(map[string]any) }
	if js := step(1)["js_instrumentation"].(map[string]any)["response"].(string); !strings.Contains(js, `"s":"abc"`) {
		t.Errorf("ui metrics answer: %s", js)
	}
	if step(3)["enter_password"].(map[string]any)["password"] != "hunter2" {
		t.Errorf("password step: %v", step(3))
	}
	if step(4)["enter_text"].(map[string]any)["text"] != "123456" || len(prompts) != 1 || prompts[0] != "Enter the code we sent" {
		t.Errorf("LoginAcid: %v, prompts %v", step(4), prompts)
	}
	totp, _ := TOTP("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", time.Now())
	if code := step(5)["enter_text"].(map[string]any)["text"]; code != totp {
		t.Errorf("2FA answered %v, want the TOTP %s", code, totp)
	}
	if h := fx.Last("onboarding/task.json").Header; h.Get("X-Guest-Token") != "g1" {
		t.Errorf("guest token header: %v", h)
	}
	if id, err := c.UserID(context.Background()); err != nil || id != "42" {
		t.Errorf("user id %q, %v", id, err)
	}
}

func TestLoginRetired(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	fx.OnStatus("onboarding/task.json", 400, `{"errors":[{"code":366,"message":"flow name LoginFlow is currently not accessible"}]}`)
	_, err := Login(context.Background(), c, Options{AuthInfo1: "gopher", Password: "x"})
	if !errors.Is(err, twitg0.ErrLoginRetired) || !strings.Contains(err.Error(), "castle_token") {
		t.Fatalf("want ErrLoginRetired, got %v", err)
	}
}

func TestLoginDenied(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	fx.On("onboarding/sso_init.json", `{}`)
	fx.On("onboarding/task.json", `{"flow_token":"t","subtasks":[{"subtask_id":"DenyLoginSubtask","cta":{"secondary_text":{"text":"Suspicious login prevented"}}}]}`)
	_, err := Login(context.Background(), c, Options{AuthInfo1: "gopher", Password: "x", DisableUIMetrics: true})
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrTwitter) || apiErr.Message != "Suspicious login prevented" {
		t.Fatalf("want X's refusal, got %v", err)
	}
	if fx.Count("js_inst") != 0 {
		t.Error("DisableUIMetrics must skip the script")
	}
}

func TestLoginCookiesFile(t *testing.T) {
	c, fx := fakex.NewClient(t)
	path := filepath.Join(t.TempDir(), "cookies.json")
	os.WriteFile(path, []byte(`{"auth_token":"saved","ct0":"c"}`), 0o600)
	if _, err := Login(context.Background(), c, Options{AuthInfo1: "gopher", Password: "x", CookiesFile: path}); err != nil {
		t.Fatal(err)
	}
	if c.Cookies()["auth_token"] != "saved" || len(fx.Calls()) != 0 {
		t.Errorf("cookies %v, %d calls", c.Cookies(), len(fx.Calls()))
	}
	if _, err := Login(context.Background(), c, Options{AuthInfo1: "gopher"}); err == nil {
		t.Error("a missing password must be refused")
	}
}
