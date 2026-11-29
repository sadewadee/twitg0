package spaces

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const (
	spacesTestLogin = `{"cookie":"PCOOKIE","user":{"id":"1peri","twitter_screen_name":"gopher","twitter_id":"42","display_name":"Gopher"}}`
	spacesTestJWT   = `{"data":{"authenticate_periscope":"JWT"}}`
)

// spacesFakePeriscope makes fx answer the Periscope login, the guest token
// and, with {"ok":true}, any other proxsee or chatman call.
func spacesFakePeriscope(fx *fakex.X) {
	fx.On("proxsee-cf.pscp.tv/api/v2/", `{"ok":true}`)
	fx.On("guest-cf.pscp.tv/api/v1/", `{"ok":true}`)
	fx.On("AuthenticatePeriscope", spacesTestJWT)
	fx.On("/api/v2/loginTwitterToken", spacesTestLogin)
	fx.On("/api/v2/authorizeToken", `{"authorization_token":"GUEST"}`)
}

// spacesSameJSON compares a request body with the expected JSON document.
func spacesSameJSON(t *testing.T, what, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%s: body is not JSON: %q", what, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: bad expectation %q: %v", what, want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

// spacesTake removes keys from a JSON object body, returning what is left
// of the body and the values taken out.
func spacesTake(t *testing.T, body string, keys ...string) (string, map[string]any) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("body is not a JSON object: %q", body)
	}
	taken := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			taken[k] = v
			delete(m, k)
		}
	}
	rest, _ := json.Marshal(m)
	return string(rest), taken
}

func TestProxseeLogin(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	p := New(c).Proxsee

	if p.PeriscopeUserID() != "" {
		t.Fatal("user known before the login")
	}
	for range 2 {
		if err := p.Login(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if fx.Count("AuthenticatePeriscope") != 1 || fx.Count("loginTwitterToken") != 1 {
		t.Fatalf("login ran %d / %d times", fx.Count("AuthenticatePeriscope"), fx.Count("loginTwitterToken"))
	}
	if v := fx.Last("AuthenticatePeriscope").Query["variables"]; v != "{}" {
		t.Errorf("variables = %q", v)
	}

	call := fx.Last("loginTwitterToken")
	if call.Method != "POST" || call.URL != "https://proxsee-cf.pscp.tv/api/v2/loginTwitterToken" {
		t.Errorf("login went to %s %s", call.Method, call.URL)
	}
	spacesSameJSON(t, "login", call.Body, `{"jwt":"JWT","vendor_id":"m5-proxsee-login-a2011357b73e","create_user":true}`)
	h := call.Header
	if h.Get("X-Periscope-User-Agent") != "Twitter/m5" || h.Get("X-Attempt") != "1" || len(h.Get("X-Idempotence")) != 64 ||
		h.Get("Content-Type") != "application/json" || h.Get("Referer") != "https://x.com/" ||
		!strings.Contains(h.Get("User-Agent"), "Chrome/131") || h.Get("sec-ch-ua-mobile") != "?0" {
		t.Errorf("not the browser headers proxsee wants: %v", h)
	}
	// A Periscope host is not x.com: no cookies, no transaction id.
	if h.Get("Cookie") != "" || h.Get("X-Client-Transaction-Id") != "" || h.Get("Authorization") != "" {
		t.Errorf("X credentials leaked to proxsee: %v", h)
	}
	if p.PeriscopeUserID() != "1peri" || p.TwitterScreenName() != "gopher" || p.TwitterID() != "42" || p.DisplayName() != "Gopher" {
		t.Errorf("bad user: %v", p.user)
	}

	// Each call draws a new idempotence key.
	if _, err := p.GetTurnServers(ctx); err != nil {
		t.Fatal(err)
	}
	if again := fx.Last("turnServers").Header.Get("X-Idempotence"); again == h.Get("X-Idempotence") || len(again) != 64 {
		t.Errorf("idempotence key reused: %q", again)
	}
}

func TestProxseeLoginFailures(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		jwt, login string
		status     int
		wantAuth   bool // false: the login must succeed
	}{
		"token object":  {jwt: `{"data":{"authenticate_periscope":{"token":"JWT"}}}`, login: spacesTestLogin, status: 200},
		"no token":      {jwt: `{"data":{}}`, login: spacesTestLogin, status: 200, wantAuth: true},
		"no cookie":     {jwt: spacesTestJWT, login: `{"user":{}}`, status: 200, wantAuth: true},
		"login refused": {jwt: spacesTestJWT, login: `bad request`, status: 400, wantAuth: true},
	} {
		c, fx := fakex.NewClient(t)
		fx.On("AuthenticatePeriscope", tc.jwt)
		fx.OnStatus("loginTwitterToken", tc.status, tc.login)
		err := New(c).Proxsee.Login(ctx, false)
		if !tc.wantAuth {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			} else {
				spacesSameJSON(t, name, fx.Last("loginTwitterToken").Body,
					`{"jwt":"JWT","vendor_id":"m5-proxsee-login-a2011357b73e","create_user":false}`)
			}
			continue
		}
		var apiErr *twitg0.APIError
		if !errors.Is(err, ErrProxseeAuth) || !errors.Is(err, ErrSpace) || !errors.As(err, &apiErr) {
			t.Errorf("%s: want ErrProxseeAuth in an *APIError, got %v", name, err)
		} else if tc.status != 200 && apiErr.StatusCode != tc.status {
			t.Errorf("%s: status = %d", name, apiErr.StatusCode)
		}
	}

	// A failure of the X query is an X error, not a Spaces one.
	c, fx := fakex.NewClient(t)
	fx.OnStatus("AuthenticatePeriscope", 401, `{}`)
	if err := New(c).Proxsee.Login(ctx, false); !errors.Is(err, twitg0.ErrUnauthorized) || errors.Is(err, ErrSpace) {
		t.Errorf("want ErrUnauthorized, got %v", err)
	}
}

func TestProxseeEndpoints(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	p := New(c).Proxsee

	type call = func() (map[string]any, error)
	for _, tc := range []struct {
		endpoint string
		call     call
		want     string // the body, session cookie aside
	}{
		{"createBroadcast", func() (map[string]any, error) { return p.CreateBroadcast(ctx, core.Vars{"title": "t"}) }, `{"title":"t"}`},
		{"endBroadcast", func() (map[string]any, error) { return p.EndBroadcast(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"prePublishScheduledAudioBroadcast", func() (map[string]any, error) { return p.PrePublishScheduledAudioBroadcast(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"cancelScheduledAudioBroadcast", func() (map[string]any, error) { return p.CancelScheduledSpace(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"getScheduledAudioBroadcasts", func() (map[string]any, error) { return p.GetScheduledSpaces(ctx) }, `{}`},
		{"reconnectHost", func() (map[string]any, error) { return p.ReconnectHost(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"associateTweetWithBroadcast", func() (map[string]any, error) { return p.AssociateTweetWithBroadcast(ctx, "b1", "t9", true) },
			`{"broadcast_id":"b1","tweet_id":"t9","tweet_external":true}`},
		{"accessChat", func() (map[string]any, error) { return p.AccessChat(ctx, "ct") }, `{"chat_token":"ct"}`},
		{"accessChatPublic", func() (map[string]any, error) { return p.AccessChatPublic(ctx, "ct") }, `{"chat_token":"ct"}`},
		{"turnServers", func() (map[string]any, error) { return p.GetTurnServers(ctx) }, `{}`},
		{"authorizeToken", func() (map[string]any, error) { return p.GetTokenForService(ctx, "guest") }, `{"service":"guest"}`},
		{"webrtcBroadcastMeta", func() (map[string]any, error) { return p.WebRTCBroadcastMeta(ctx, core.Vars{"a": 1}) }, `{"a":1}`},
		{"webrtcPlaybackMeta", func() (map[string]any, error) { return p.WebRTCPlaybackMeta(ctx, core.Vars{"b": 2}) }, `{"b":2}`},
		{"someFutureEndpoint", func() (map[string]any, error) { return p.Post(ctx, "someFutureEndpoint", nil) }, `{}`},
	} {
		resp, err := tc.call()
		if err != nil {
			t.Errorf("%s: %v", tc.endpoint, err)
			continue
		}
		if len(resp) == 0 {
			t.Errorf("%s: response not decoded: %v", tc.endpoint, resp)
		}
		got := fx.Last("proxsee-cf.pscp.tv/api/v2/" + tc.endpoint)
		if got.Method != "POST" || got.Header.Get("X-Periscope-User-Agent") == "" {
			t.Errorf("%s: %s with headers %v", tc.endpoint, got.Method, got.Header)
		}
		body, taken := spacesTake(t, got.Body, "cookie")
		if taken["cookie"] != "PCOOKIE" {
			t.Errorf("%s: session cookie = %v", tc.endpoint, taken["cookie"])
		}
		spacesSameJSON(t, tc.endpoint, body, tc.want)
	}
	if fx.Count("loginTwitterToken") != 1 {
		t.Errorf("logged in %d times", fx.Count("loginTwitterToken"))
	}
}

func TestProxseePublishBroadcast(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	p := New(c).Proxsee
	if _, err := p.PublishBroadcast(context.Background(), core.Vars{"broadcast_id": "b1", "locale": "fr-fr"}); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "publish", fx.Last("publishBroadcast").Body, `{"cookie":"PCOOKIE","broadcast_id":"b1","locale":"fr-fr",
		"accept_guests":true,"bit_rate":0,"camera_rotation":0,"has_location":false,"invitees_twitter":[],"lock":[],
		"lock_private_channels":[],"topics":[],"lat":0,"lng":0,"friend_chat":false,"private_chat":false,
		"enable_sparkles":false,"hidden":false}`)
	if spacesDefaultPublish["locale"] != "en-us" || len(spacesDefaultPublish) != 15 {
		t.Errorf("the default publish payload was modified: %v", spacesDefaultPublish)
	}
}

func TestProxseeChatHistory(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("chat.example/chatapi/v1/history", `{"messages":[],"cursor":"c2"}`)
	ctx := context.Background()
	p := New(c).Proxsee

	resp, err := p.GetChatHistory(ctx, "https://chat.example", "AT", nil)
	if err != nil || jsonx.Str(resp, "cursor") != "c2" {
		t.Fatal(resp, err)
	}
	call := fx.Last("chatapi/v1/history")
	spacesSameJSON(t, "history", call.Body, `{"access_token":"AT","cursor":null,"limit":1000,"since":null,"quick_get":true}`)
	// The chat host gets neither the proxsee session nor its headers, and
	// needs no login.
	if call.Header.Get("X-Periscope-User-Agent") != "" || call.Header.Get("Content-Type") != "application/json" || len(fx.Calls()) != 1 {
		t.Errorf("headers %v after %d calls", call.Header, len(fx.Calls()))
	}

	if _, err = p.GetChatHistory(ctx, "https://chat.example", "AT", &ChatHistoryOptions{Cursor: "c1", Limit: 5, Since: 12, NoQuickGet: true}); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "history options", fx.Last("chatapi/v1/history").Body,
		`{"access_token":"AT","cursor":"c1","limit":5,"since":12,"quick_get":false}`)
}

func TestSpacesPostJSONErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	p := New(c).Proxsee

	fx.OnStatus("/api/v2/endBroadcast", 403, `{"msg":"not yours"}`)
	_, err := p.EndBroadcast(ctx, "b1")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != ErrSpace || apiErr.StatusCode != 403 || !strings.Contains(apiErr.Message, "not yours") {
		t.Fatalf("want ErrSpace with status 403, got %v", err)
	}
	if errors.Is(err, ErrProxseeAuth) {
		t.Fatal("a refused call is not a login failure")
	}

	fx.On("/api/v2/endBroadcast", `<html>oops</html>`)
	if _, err = p.EndBroadcast(ctx, "b1"); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "non-JSON") {
		t.Fatalf("want ErrSpace for a non-JSON body, got %v", err)
	}

	for _, body := range []string{`null`, `[1,2]`} {
		fx.On("/api/v2/endBroadcast", body)
		resp, err := p.EndBroadcast(ctx, "b1")
		if err != nil || resp == nil || len(resp) != 0 {
			t.Fatalf("%s: want an empty object, got %v, %v", body, resp, err)
		}
	}
}
