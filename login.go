package twitg0

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// loginRetiredMsg explains why password login cannot work against X as it
// stands. It is the message of the original's LoginRetired.
const loginRetiredMsg = "X no longer serves the LoginFlow onboarding task this method drives; " +
	`it answers code 366, "flow name LoginFlow is currently not accessible". ` +
	"Measured against live x.com: /i/flow/login redirects to " +
	"/i/jf/onboarding/web and the site now posts to " +
	"/i/jfapi/onboarding/web/actions/begin_login, which requires a ~5 KB " +
	"$castle_token produced by obfuscated in-page JavaScript, and offers " +
	"passkey/WebAuthn as a first-factor path. None of that is reachable " +
	"from a plain HTTP client. Authenticate with cookies instead - see " +
	"Client.SetCookies and Client.LoadCookies."

// loginRetiredError is ErrLoginRetired carrying the explanation and the
// failure it was raised from.
type loginRetiredError struct{ cause error }

func (e *loginRetiredError) Error() string {
	return ErrLoginRetired.Error() + ": " + loginRetiredMsg
}

func (e *loginRetiredError) Unwrap() []error { return []error{ErrLoginRetired, e.cause} }

// LoginOptions are the arguments of Login.
type LoginOptions struct {
	// AuthInfo1 is the first piece of identification: user name, email
	// address or phone number. Required.
	AuthInfo1 string
	// AuthInfo2 is a second one, asked for when X wants to confirm who
	// logs in. Optional but recommended.
	AuthInfo2 string
	// Password of the account. Required.
	Password string
	// TOTPSecret is the base32 secret of the account's authenticator app;
	// with it the two-factor code is derived locally.
	TOTPSecret string
	// CookiesFile: if the file exists the cookies are loaded from it and
	// no login happens; after a successful login they are saved to it.
	CookiesFile string
	// DisableUIMetrics skips running X's obfuscated ui_metrics script and
	// sends an empty answer instead. Running it (the default; needs
	// WithUIMetrics) may reduce the risk of the account being suspended.
	DisableUIMetrics bool
	// CodeCallback is called when the flow asks for a code that cannot be
	// derived locally: the confirmation code X mails out, or a 2FA code
	// when TOTPSecret is empty. It receives X's prompt.
	//
	// Kept deviation: the original falls back to print() and input() on
	// stdin when this is nil. A library does not read the terminal, so
	// Login returns an error there instead (client.py:779-783).
	CodeCallback func(ctx context.Context, prompt string) (string, error)
}

// Login logs into the account through X's onboarding flow.
//
// Deprecated: this no longer works. X retired the flow, and Login fails
// with ErrLoginRetired where the original raises LoginRetired (the
// x-client-transaction-id handshake cannot run without a session). It is
// kept for parity; use SetCookies or LoadCookies.
//
// It returns the last flow response, or nil when the flow ended without
// subtasks (or the cookies were loaded from CookiesFile).
func (c *Client) Login(ctx context.Context, o LoginOptions) (map[string]any, error) {
	c.restoreCookies(nil)

	if o.CookiesFile != "" {
		if _, err := os.Stat(o.CookiesFile); err == nil {
			return nil, c.LoadCookies(o.CookiesFile)
		}
	}

	guestToken, err := c.loginGuestToken(ctx)
	if err != nil {
		if errors.Is(err, ErrClientTransaction) {
			return nil, &loginRetiredError{cause: err}
		}
		return nil, err
	}
	flow := &loginFlow{c: c, guestToken: guestToken}

	if err := flow.execute(ctx, nil, loginFlowStart()); err != nil {
		return nil, err
	}
	if err := flow.ssoInit(ctx, "apple"); err != nil {
		return nil, err
	}

	uiMetrics := ""
	if !o.DisableUIMetrics {
		if uiMetrics, err = c.solveUIMetrics(ctx); err != nil {
			return nil, err
		}
	}

	next := func(id string, extra vars) vars { return merge(vars{"subtask_id": id}, extra) }
	steps := []vars{
		next("LoginJsInstrumentationSubtask", vars{"js_instrumentation": vars{"response": uiMetrics, "link": "next_link"}}),
		next("LoginEnterUserIdentifierSSO", vars{"settings_list": vars{
			"setting_responses": []any{vars{
				"key":           "user_identifier",
				"response_data": vars{"text_data": vars{"result": o.AuthInfo1}},
			}},
			"link": "next_link",
		}}),
	}
	for _, s := range steps {
		if err := flow.execute(ctx, []vars{s}); err != nil {
			return nil, err
		}
	}

	if flow.taskID() == "LoginEnterAlternateIdentifierSubtask" {
		err := flow.execute(ctx, []vars{next("LoginEnterAlternateIdentifierSubtask",
			vars{"enter_text": vars{"text": o.AuthInfo2, "link": "next_link"}})})
		if err != nil {
			return nil, err
		}
	}
	if err := flow.denied(); err != nil {
		return nil, err
	}

	err = flow.execute(ctx, []vars{next("LoginEnterPassword",
		vars{"enter_password": vars{"password": o.Password, "link": "next_link"}})})
	if err != nil {
		return nil, err
	}
	if err := flow.denied(); err != nil {
		return nil, err
	}

	// X hands out LoginAcid and LoginTwoFactorAuthChallenge in whatever
	// order it likes, and an account can be asked for both: keep consuming
	// challenges until none is left.
	for range 4 {
		task := flow.taskID()
		var code string
		switch {
		case task == "LoginAcid":
			code, err = askLoginCode(ctx, o.CodeCallback, flow.prompt())
		case task == "LoginTwoFactorAuthChallenge" && o.TOTPSecret == "":
			code, err = askLoginCode(ctx, o.CodeCallback, flow.prompt())
		case task == "LoginTwoFactorAuthChallenge":
			code, err = totpCode(o.TOTPSecret, time.Now())
		default:
			err = errNoChallenge
		}
		if errors.Is(err, errNoChallenge) {
			break
		}
		if err != nil {
			return nil, err
		}
		err = flow.execute(ctx, []vars{next(task, vars{"enter_text": vars{"text": code, "link": "next_link"}})})
		if err != nil {
			return nil, err
		}
		if err := flow.denied(); err != nil {
			return nil, err
		}
	}

	// Only answer the duplication check when X is actually asking for it.
	if flow.taskID() == "AccountDuplicationCheck" {
		err := flow.execute(ctx, []vars{next("AccountDuplicationCheck",
			vars{"check_logged_in_account": vars{"link": "AccountDuplicationCheck_false"}})})
		if err != nil {
			return nil, err
		}
	}

	if o.CookiesFile != "" {
		if err := c.SaveCookies(o.CookiesFile); err != nil {
			return nil, err
		}
	}

	if len(getSlice(flow.response, "subtasks")) == 0 {
		return nil, nil
	}
	userID, _ := firstOf(findAll(flow.response, "id_str", true))
	if userID == nil {
		return nil, newErr(ErrTwitter, "Login did not complete - X returned no account. Last subtask: %s", flow.taskID())
	}
	c.mu.Lock()
	c.userID = fmt.Sprint(userID)
	c.mu.Unlock()
	resp, _ := flow.response.(map[string]any)
	return resp, nil
}

// errNoChallenge ends the challenge loop of Login.
var errNoChallenge = errors.New("no challenge")

func firstOf(v []any) (any, bool) {
	if len(v) == 0 {
		return nil, false
	}
	return v[0], true
}

// loginGuestToken is guest_activate: the guest token the onboarding flow
// runs under.
func (c *Client) loginGuestToken(ctx context.Context) (string, error) {
	h := c.headers()
	h.Del("X-Twitter-Active-User")
	h.Del("X-Twitter-Auth-Type")
	data, _, err := c.post(ctx, v11GuestActivate, &call{Header: h, Body: []byte{}})
	if err != nil {
		return "", err
	}
	token := getStr(data, "guest_token")
	if token == "" {
		return "", newErr(ErrTwitter, "guest activation returned no token")
	}
	return token, nil
}

// loginFlow is the original's Flow: the guest token, and the last answer of
// the onboarding endpoint, whose flow_token the next call hands back.
type loginFlow struct {
	c          *Client
	guestToken string
	response   any
}

// execute is Flow.execute_task: one post to the onboarding endpoint.
// start is the body of the first call (it also sets the flow_name query).
func (f *loginFlow) execute(ctx context.Context, subtaskInputs []vars, start ...vars) error {
	data := vars{}
	var query map[string][]string
	if len(start) > 0 {
		data = merge(start[0])
		query = map[string][]string{"flow_name": {"login"}}
	}
	if token := f.token(); token != "" {
		data["flow_token"] = token
	}
	// Python sends list(subtask_inputs): an empty list on the first call.
	if subtaskInputs == nil {
		subtaskInputs = []vars{}
	}
	data["subtask_inputs"] = subtaskInputs

	h := http.Header{}
	h.Set("x-guest-token", f.guestToken)
	h.Set("Authorization", "Bearer "+Token)
	if csrf := f.c.cookie("ct0"); csrf != "" {
		h.Set("x-csrf-token", csrf)
		h.Set("x-twitter-auth-type", "OAuth2Session")
	}
	resp, _, err := f.c.post(ctx, v11OnboardingTask, &call{Header: h, JSON: data, Query: query})
	if err != nil {
		return err
	}
	f.response = resp
	return nil
}

// ssoInit is Flow.sso_init.
func (f *loginFlow) ssoInit(ctx context.Context, provider string) error {
	h := f.c.headers()
	h.Set("x-guest-token", f.guestToken)
	h.Del("X-Twitter-Active-User")
	h.Del("X-Twitter-Auth-Type")
	_, _, err := f.c.post(ctx, v11OnboardingSsoInit, &call{Header: h, JSON: vars{"provider": provider}})
	return err
}

func (f *loginFlow) token() string { return getStr(f.response, "flow_token") }

// taskID is the id of the first subtask, "" when there is none.
func (f *loginFlow) taskID() string { return getStr(f.response, "subtasks", 0, "subtask_id") }

// prompt is the text X shows with a code challenge.
func (f *loginFlow) prompt() string {
	v, _ := firstOf(findAll(f.response, "secondary_text", true))
	return getStr(v, "text")
}

// denied is the DenyLoginSubtask check: X refuses the login and says why.
func (f *loginFlow) denied() error {
	if f.taskID() != "DenyLoginSubtask" {
		return nil
	}
	return newErr(ErrTwitter, "%s", getStr(f.response, "subtasks", 0, "cta", "secondary_text", "text"))
}

func askLoginCode(ctx context.Context, cb func(context.Context, string) (string, error), prompt string) (string, error) {
	if cb == nil {
		return "", fmt.Errorf("twitg0: the login flow asks for a code (%q) but LoginOptions.CodeCallback is nil", prompt)
	}
	return cb(ctx, prompt)
}

// loginFlowStart is the body of the first onboarding call.
func loginFlowStart() vars {
	return vars{
		"input_flow_data": vars{"flow_context": vars{
			"debug_overrides": vars{},
			"start_location":  vars{"location": "splash_screen"},
		}},
		"subtask_versions": loginSubtaskVersions,
	}
}

var loginSubtaskVersions = map[string]int{
	"action_list": 2, "alert_dialog": 1, "app_download_cta": 1, "check_logged_in_account": 1,
	"choice_selection": 3, "contacts_live_sync_permission_prompt": 0, "cta": 7,
	"email_verification": 2, "end_flow": 1, "enter_date": 1, "enter_email": 2, "enter_password": 5,
	"enter_phone": 2, "enter_recaptcha": 1, "enter_text": 5, "enter_username": 2, "generic_urt": 3,
	"in_app_notification": 1, "interest_picker": 3, "js_instrumentation": 1, "menu_dialog": 1,
	"notifications_permission_prompt": 2, "open_account": 2, "open_home_timeline": 1, "open_link": 1,
	"phone_verification": 4, "privacy_options": 1, "security_key": 3, "select_avatar": 4,
	"select_banner": 2, "settings_list": 7, "show_code": 1, "sign_up": 2, "sign_up_review": 4,
	"tweet_selection_urt": 1, "update_users": 1, "upload_media": 1, "user_recommendations_list": 4,
	"user_recommendations_urt": 1, "wait_spinner": 3, "web_modal": 1,
}

// totpCode is RFC 6238 TOTP with SHA-1, a 30 second step and 6 digits
// (pyotp.TOTP(secret).now()). The secret is base32, case-insensitive,
// padding optional.
func totpCode(secret string, at time.Time) (string, error) {
	s := strings.ToUpper(secret)
	if r := len(s) % 8; r != 0 {
		s += strings.Repeat("=", 8-r)
	}
	key, err := base32.StdEncoding.DecodeString(s)
	if err != nil {
		return "", fmt.Errorf("twitg0: invalid TOTP secret: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000), nil
}
