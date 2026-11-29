package login

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// RetiredMessage explains why the flow ends in ErrLoginRetired.
const RetiredMessage = "X no longer serves the LoginFlow onboarding task this method drives; " +
	`it answers code 366, "flow name LoginFlow is currently not accessible". ` +
	"Measured against live x.com: /i/flow/login redirects to /i/jf/onboarding/web and the site now posts to " +
	"/i/jfapi/onboarding/web/actions/begin_login, which requires a ~5 KB $castle_token produced by obfuscated " +
	"in-page JavaScript, and offers passkey/WebAuthn as a first-factor path. None of that is reachable from a " +
	"plain HTTP client. Authenticate with cookies instead - see Client.SetCookies and Client.LoadCookies."

// codeRetired is X's answer to a request for the retired flow.
const codeRetired = 366

// Options are the credentials and choices of a login.
type Options struct {
	// AuthInfo1 is the username, email or phone number; AuthInfo2 the
	// alternate identifier X asks for when it doubts the first one.
	AuthInfo1, AuthInfo2 string
	Password             string
	// TOTPSecret answers a two-factor challenge without asking; without it
	// CodeCallback is asked for the code.
	TOTPSecret string
	// CookiesFile, when it exists, is loaded instead of logging in, and is
	// written after a successful login.
	CookiesFile string
	// DisableUIMetrics answers the JavaScript instrumentation step with an
	// empty response instead of running X's script.
	DisableUIMetrics bool
	// CodeCallback is asked for the codes X sends (email or SMS, or a 2FA
	// code with no TOTPSecret), with X's prompt. Nil prints the prompt and
	// reads a line from standard input.
	CodeCallback func(ctx context.Context, prompt string) (string, error)
}

// subtaskVersions are the subtask versions the web client declares when it
// starts the flow.
var subtaskVersions = map[string]any{
	"action_list": 2, "alert_dialog": 1, "app_download_cta": 1, "check_logged_in_account": 1,
	"choice_selection": 3, "contacts_live_sync_permission_prompt": 0, "cta": 7, "email_verification": 2,
	"end_flow": 1, "enter_date": 1, "enter_email": 2, "enter_password": 5, "enter_phone": 2,
	"enter_recaptcha": 1, "enter_text": 5, "enter_username": 2, "generic_urt": 3, "in_app_notification": 1,
	"interest_picker": 3, "js_instrumentation": 1, "menu_dialog": 1, "notifications_permission_prompt": 2,
	"open_account": 2, "open_home_timeline": 1, "open_link": 1, "phone_verification": 4, "privacy_options": 1,
	"security_key": 3, "select_avatar": 4, "select_banner": 2, "settings_list": 7, "show_code": 1, "sign_up": 2,
	"sign_up_review": 4, "tweet_selection_urt": 1, "update_users": 1, "upload_media": 1,
	"user_recommendations_list": 4, "user_recommendations_urt": 1, "wait_spinner": 3, "web_modal": 1,
}

// Login logs c in through the onboarding flow and returns X's last reply
// (nil when the cookies came from Options.CookiesFile, or when the flow
// ended with nothing left to answer). It clears c's cookies first.
//
// Against today's x.com it returns an error matching twitg0.ErrLoginRetired:
// see the package documentation.
func Login(ctx context.Context, c *twitg0.Client, o Options) (map[string]any, error) {
	if o.AuthInfo1 == "" || o.Password == "" {
		return nil, errors.New("login: AuthInfo1 and Password are required")
	}
	c.ClearCookies()

	if o.CookiesFile != "" {
		if _, err := os.Stat(o.CookiesFile); err == nil {
			return nil, c.LoadCookies(o.CookiesFile)
		}
	}

	guestToken, err := guestToken(ctx, c)
	if err != nil {
		if errors.Is(err, twitg0.ErrClientTransaction) {
			// The handshake needs a logged-in home page; while logging in
			// there are no cookies yet.
			return nil, retired(err)
		}
		return nil, err
	}

	flow := NewFlow(c, guestToken)
	step := func(data map[string]any, params url.Values, inputs ...map[string]any) error {
		err := flow.ExecuteTask(ctx, data, params, inputs...)
		var apiErr *twitg0.APIError
		if errors.As(err, &apiErr) && apiErr.Code == codeRetired {
			return retired(err)
		}
		return err
	}
	denied := func() error {
		if flow.TaskID() != "DenyLoginSubtask" {
			return nil
		}
		return &twitg0.APIError{Kind: twitg0.ErrTwitter,
			Message: jsonx.Str(flow.Response, "subtasks", 0, "cta", "secondary_text", "text")}
	}

	if err := step(map[string]any{
		"input_flow_data": map[string]any{
			"flow_context": map[string]any{
				"debug_overrides": map[string]any{},
				"start_location":  map[string]any{"location": "splash_screen"},
			},
		},
		"subtask_versions": subtaskVersions,
	}, url.Values{"flow_name": {"login"}}); err != nil {
		return nil, err
	}
	if err := flow.SSOInit(ctx, "apple"); err != nil {
		return nil, err
	}

	uiMetrics := ""
	if !o.DisableUIMetrics {
		script, err := fetchUIMetrics(ctx, c)
		if err != nil {
			return nil, err
		}
		if uiMetrics, err = SolveUIMetrics(script); err != nil {
			return nil, err
		}
	}
	if err := step(nil, nil, map[string]any{
		"subtask_id":         "LoginJsInstrumentationSubtask",
		"js_instrumentation": map[string]any{"response": uiMetrics, "link": "next_link"},
	}); err != nil {
		return nil, err
	}
	if err := step(nil, nil, map[string]any{
		"subtask_id": "LoginEnterUserIdentifierSSO",
		"settings_list": map[string]any{
			"setting_responses": []any{map[string]any{
				"key":           "user_identifier",
				"response_data": map[string]any{"text_data": map[string]any{"result": o.AuthInfo1}},
			}},
			"link": "next_link",
		},
	}); err != nil {
		return nil, err
	}
	if flow.TaskID() == "LoginEnterAlternateIdentifierSubtask" {
		if err := step(nil, nil, map[string]any{
			"subtask_id": "LoginEnterAlternateIdentifierSubtask",
			"enter_text": map[string]any{"text": o.AuthInfo2, "link": "next_link"},
		}); err != nil {
			return nil, err
		}
	}
	if err := denied(); err != nil {
		return nil, err
	}
	if err := step(nil, nil, map[string]any{
		"subtask_id":     "LoginEnterPassword",
		"enter_password": map[string]any{"password": o.Password, "link": "next_link"},
	}); err != nil {
		return nil, err
	}
	if err := denied(); err != nil {
		return nil, err
	}

	// X hands out LoginAcid and LoginTwoFactorAuthChallenge in any order,
	// and can ask for both: keep answering until neither is left.
	for range 4 {
		var subtask, code string
		switch flow.TaskID() {
		case "LoginAcid":
			subtask = "LoginAcid"
			if code, err = ask(ctx, o, flow); err != nil {
				return nil, err
			}
		case "LoginTwoFactorAuthChallenge":
			subtask = "LoginTwoFactorAuthChallenge"
			if o.TOTPSecret != "" {
				code, err = TOTP(o.TOTPSecret, time.Now())
			} else {
				code, err = ask(ctx, o, flow)
			}
			if err != nil {
				return nil, err
			}
		}
		if subtask == "" {
			break
		}
		if err := step(nil, nil, map[string]any{
			"subtask_id": subtask,
			"enter_text": map[string]any{"text": code, "link": "next_link"},
		}); err != nil {
			return nil, err
		}
		if err := denied(); err != nil {
			return nil, err
		}
	}

	if flow.TaskID() == "AccountDuplicationCheck" {
		if err := step(nil, nil, map[string]any{
			"subtask_id":              "AccountDuplicationCheck",
			"check_logged_in_account": map[string]any{"link": "AccountDuplicationCheck_false"},
		}); err != nil {
			return nil, err
		}
	}

	if o.CookiesFile != "" {
		if err := c.SaveCookies(o.CookiesFile); err != nil {
			return nil, err
		}
	}
	if len(jsonx.Slice(flow.Response, "subtasks")) == 0 {
		return nil, nil
	}
	userID := jsonx.Str(jsonx.FindFirst(flow.Response, "id_str"))
	if userID == "" {
		return nil, &twitg0.APIError{Kind: twitg0.ErrTwitter,
			Message: "login did not complete - X returned no account. Last subtask: " + flow.TaskID()}
	}
	core.From(c).SetUserID(userID)
	return flow.Response, nil
}

func retired(cause error) error {
	return fmt.Errorf("%w: %s (%w)", twitg0.ErrLoginRetired, RetiredMessage, cause)
}

// guestToken activates a guest token for the flow without turning c into
// a guest client.
func guestToken(ctx context.Context, c *twitg0.Client) (string, error) {
	s := core.From(c)
	h := s.Headers()
	h.Del("X-Twitter-Active-User")
	h.Del("X-Twitter-Auth-Type")
	h.Del("X-Csrf-Token")
	resp, _, err := s.Post(ctx, api.V11GuestActivate, &core.Call{Header: h})
	if err != nil {
		return "", err
	}
	token := jsonx.Str(resp, "guest_token")
	if token == "" {
		return "", &twitg0.APIError{Kind: twitg0.ErrTwitter, Message: "guest activation returned no token"}
	}
	return token, nil
}

// fetchUIMetrics downloads the instrumentation script; the web client
// still loads it from twitter.com.
func fetchUIMetrics(ctx context.Context, c *twitg0.Client) (string, error) {
	resp, err := core.From(c).Send(ctx, http.MethodGet, "https://twitter.com/i/js_inst?c_name=ui_metrics", http.Header{}, nil, true)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", &twitg0.APIError{Kind: core.StatusKind(resp.StatusCode), StatusCode: resp.StatusCode,
			Message: "ui_metrics script: " + core.Truncate(string(resp.Body), 200)}
	}
	return string(resp.Body), nil
}

// ask gets a code from the caller, showing X's prompt.
func ask(ctx context.Context, o Options, flow *Flow) (string, error) {
	prompt := jsonx.Str(jsonx.FindFirst(flow.Response, "secondary_text"), "text")
	if o.CodeCallback != nil {
		return o.CodeCallback(ctx, prompt)
	}
	fmt.Println(prompt)
	fmt.Print(">>> ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
