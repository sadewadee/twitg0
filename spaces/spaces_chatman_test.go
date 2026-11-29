package spaces

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

func TestChatmanInitialize(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	m := New(c).Chatman

	if _, err := m.MuteSpace(ctx, "b1"); err == nil {
		t.Fatal("a call before Initialize must fail")
	}
	if len(fx.Calls()) != 0 {
		t.Fatalf("an uninitialized chatman sent %d requests", len(fx.Calls()))
	}

	if err := m.Initialize(ctx, "CHAT1"); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "authorizeToken", fx.Last("authorizeToken").Body, `{"service":"guest","cookie":"PCOOKIE"}`)

	if _, err := m.LowerHand(ctx, "s1", "b1"); err != nil {
		t.Fatal(err)
	}
	call := fx.Last("guest-cf.pscp.tv")
	if call.Method != "POST" || call.URL != "https://guest-cf.pscp.tv/api/v1/audiospace/lowerHand" {
		t.Errorf("went to %s %s", call.Method, call.URL)
	}
	// Chatman is authorised by the bare guest token and nothing else.
	if h := call.Header; h.Get("Authorization") != "GUEST" || h.Get("Content-Type") != "application/json" ||
		h.Get("Cookie") != "" || h.Get("X-Periscope-User-Agent") != "" || h.Get("X-Client-Transaction-Id") != "" {
		t.Errorf("headers = %v", call.Header)
	}
	spacesSameJSON(t, "lowerHand", call.Body, `{"session_uuid":"s1","broadcast_id":"b1","chat_token":"CHAT1"}`)

	// The guest token is account-scoped and fetched once; the chat token
	// follows the Space, and "" keeps the current one.
	for _, tc := range []struct{ token, want string }{{"CHAT2", "CHAT2"}, {"", "CHAT2"}} {
		if err := m.Initialize(ctx, tc.token); err != nil {
			t.Fatal(err)
		}
		if _, err := m.RejectRequest(ctx, "s1"); err != nil {
			t.Fatal(err)
		}
		spacesSameJSON(t, "reject", fx.Last("request/reject").Body, `{"session_uuid":"s1","chat_token":"`+tc.want+`"}`)
	}
	if n := fx.Count("authorizeToken"); n != 1 {
		t.Errorf("guest token fetched %d times", n)
	}
}

func TestChatmanInitializeFailures(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	m := New(c).Chatman

	fx.On("/api/v2/authorizeToken", `{"nope":1}`)
	if err := m.Initialize(ctx, ""); !errors.Is(err, ErrSpace) || errors.Is(err, ErrProxseeAuth) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
	// A chatman without a chat token sends null, as the web client would.
	fx.On("/api/v2/authorizeToken", `{"authorization_token":"GUEST"}`)
	if err := m.Initialize(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EndAudioSpace(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "endAudiospace", fx.Last("endAudiospace").Body, `{"broadcast_id":"b1","chat_token":null}`)
}

func TestChatmanEndpoints(t *testing.T) {
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	ctx := context.Background()
	m := New(c).Chatman
	if err := m.Initialize(ctx, "CHAT"); err != nil {
		t.Fatal(err)
	}
	day := float64(time.Now().UTC().Day())

	type res = map[string]any
	for _, tc := range []struct {
		endpoint string
		ntp      bool // carries the two NTP fields
		call     func() (res, error)
		want     string // the body, chat token and NTP fields aside
	}{
		{"audiospace/join", true, func() (res, error) { return m.JoinAsSpeaker(ctx, "b1", false, true) },
			`{"broadcast_id":"b1","join_as_admin":false,"should_auto_join":true}`},
		{"audiospace/stream/negotiate", false, func() (res, error) { return m.NegotiateStream(ctx, "s1") }, `{"session_uuid":"s1"}`},
		{"audiospace/stream/publish", true, func() (res, error) { return m.PublishStream(ctx, "s1", nil) }, `{"session_uuid":"s1"}`},
		{"audiospace/stream/publish", true, func() (res, error) { return m.PublishStream(ctx, "s1", core.Vars{"x": "y"}) }, `{"session_uuid":"s1","x":"y"}`},
		{"audiospace/stream/end", true, func() (res, error) { return m.EndStream(ctx, "s1") }, `{"session_uuid":"s1"}`},
		{"audiospace/admin/endAudiospace", false, func() (res, error) { return m.EndAudioSpace(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"audiospace/admin/setAudiospaceSettings", false, func() (res, error) { return m.SetSpaceSettings(ctx, "b1", SpaceSpeakersEveryone, nil, nil) },
			`{"broadcast_id":"b1","conversation_controls":2,"topics":[],"mentioned_twitter_user_ids":[]}`},
		{"audiospace/admin/setAudiospaceSettings", false, func() (res, error) {
			return m.SetSpaceSettings(ctx, "b1", SpaceSpeakersByApproval, []any{"t1"}, []string{"7"})
		}, `{"broadcast_id":"b1","conversation_controls":0,"topics":["t1"],"mentioned_twitter_user_ids":["7"]}`},
		{"audiospace/muteSpeaker", true, func() (res, error) { return m.MuteSpeaker(ctx, "s1", "b1") }, `{"session_uuid":"s1","broadcast_id":"b1"}`},
		{"audiospace/unmuteSpeaker", true, func() (res, error) { return m.UnmuteSpeaker(ctx, "s1", "b1") }, `{"session_uuid":"s1","broadcast_id":"b1"}`},
		{"audiospace/admin/muteSpace", true, func() (res, error) { return m.MuteSpace(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"audiospace/admin/unmuteSpace", true, func() (res, error) { return m.UnmuteSpace(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"audiospace/raiseHand", false, func() (res, error) { return m.RaiseHand(ctx, "s1", "b1", "") },
			`{"session_uuid":"s1","broadcast_id":"b1","emoji":"✋"}`},
		{"audiospace/raiseHand", false, func() (res, error) { return m.RaiseHand(ctx, "s1", "b1", "👋") },
			`{"session_uuid":"s1","broadcast_id":"b1","emoji":"👋"}`},
		{"audiospace/lowerHand", false, func() (res, error) { return m.LowerHand(ctx, "s1", "b1") }, `{"session_uuid":"s1","broadcast_id":"b1"}`},
		{"audiospace/request/approve", true, func() (res, error) { return m.ApproveRequest(ctx, "s1") }, `{"session_uuid":"s1"}`},
		{"audiospace/request/reject", false, func() (res, error) { return m.RejectRequest(ctx, "s1") }, `{"session_uuid":"s1"}`},
		{"audiospace/request/submit", true, func() (res, error) { return m.SubmitSpeakerRequest(ctx, "b1") }, `{"broadcast_id":"b1"}`},
		{"audiospace/request/cancel", true, func() (res, error) { return m.CancelSpeakerRequest(ctx, "b1", "s1") },
			`{"broadcast_id":"b1","session_uuid":"s1"}`},
		{"audiospace/admin/removeParticipant", true, func() (res, error) { return m.RemoveParticipant(ctx, "b1", []string{"7", "8"}) },
			`{"broadcast_id":"b1","twitter_user_ids":["7","8"]}`},
		{"audiospace/admin/addAdmin", true, func() (res, error) { return m.AddAdmin(ctx, "b1", "7") }, `{"broadcast_id":"b1","twitter_user_id":"7"}`},
		{"audiospace/removeAdmin", true, func() (res, error) { return m.RemoveAdmin(ctx, "b1", "s1", "7") },
			`{"broadcast_id":"b1","session_uuid":"s1","twitter_user_id":"7"}`},
		{"audiospace/admin/invite", false, func() (res, error) { return m.AdminInvite(ctx, "b1", []string{"42"}, "") },
			`{"broadcast_id":"b1","twitter_user_ids":["42"],"session_uuid":""}`},
		{"audiospace/stream/eject", true, func() (res, error) { return m.StreamEject(ctx, "s1", 11, 4503599627370497, "b1", 33) },
			`{"session_uuid":"s1","webrtc_handle_id":11,"webrtc_session_id":4503599627370497,"janus_room_id":"b1","janus_participant_id":33}`},
		{"audiospace/call/status", false, func() (res, error) { return m.GetCallStatus(ctx, "b1", true) },
			`{"broadcast_id":"b1","include_non_active_sessions":true}`},
	} {
		resp, err := tc.call()
		if err != nil || !jsonx.Bool(resp, "ok") {
			t.Errorf("%s: %v, %v", tc.endpoint, resp, err)
			continue
		}
		got := fx.Last("guest-cf.pscp.tv")
		if got.URL != "https://guest-cf.pscp.tv/api/v1/"+tc.endpoint {
			t.Errorf("%s went to %s", tc.endpoint, got.URL)
		}
		body, taken := spacesTake(t, got.Body, "chat_token", "ntpForBroadcasterFrame", "ntpForLiveFrame")
		spacesSameJSON(t, tc.endpoint, body, tc.want)
		if taken["chat_token"] != "CHAT" {
			t.Errorf("%s: chat_token = %v", tc.endpoint, taken["chat_token"])
		}
		// The NTP fields are the UTC day of the month times 1e9.
		a, hasA := taken["ntpForBroadcasterFrame"]
		b, hasB := taken["ntpForLiveFrame"]
		if hasA != tc.ntp || hasB != tc.ntp || (tc.ntp && (a != day*1e9 || b != day*1e9)) {
			t.Errorf("%s: ntp fields = %v, %v (want them: %v)", tc.endpoint, a, b, tc.ntp)
		}
	}
}
