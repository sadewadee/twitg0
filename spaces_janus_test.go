package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const janusTestURL = "https://gw.test/janus"

// fakeJanus replays the Janus gateway of X: POSTs are answered at once, and
// the events a test queues come out of the GET long poll one by one.
type fakeJanus struct {
	t  *testing.T
	mu sync.Mutex
	// events are the long-poll answers, oldest first.
	events []string
	// posts records every POST as (path after /janus, decoded body).
	posts []janusPost
	// onMessage may queue events and replace the answer of a plugin
	// message; "" answers {"janus":"ack"}.
	onMessage func(f *fakeJanus, handle string, body map[string]any, msg map[string]any) string
	handles   int
	polls     int
}

type janusPost struct {
	Path   string
	Body   map[string]any
	Header http.Header
}

func newFakeJanus(t *testing.T, fx *fakeX) *fakeJanus {
	f := &fakeJanus{t: t}
	fx.onFunc("gw.test/janus", f.serve)
	return f
}

func (f *fakeJanus) queue(events ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, events...)
}

func (f *fakeJanus) serve(call fakeCall) (int, string) {
	path := strings.TrimPrefix(strings.TrimPrefix(call.URL, janusTestURL), "/")
	if call.Method == http.MethodGet {
		f.mu.Lock()
		f.polls++
		if len(f.events) > 0 {
			ev := f.events[0]
			f.events = f.events[1:]
			f.mu.Unlock()
			return 200, ev
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		return 200, `{}`
	}
	var msg map[string]any
	_ = json.Unmarshal([]byte(call.Body), &msg)
	f.mu.Lock()
	f.posts = append(f.posts, janusPost{path, msg, call.Header})
	f.mu.Unlock()
	tx, _ := msg["transaction"].(string)
	switch msg["janus"] {
	case "create":
		return 200, `{"janus":"success","transaction":"` + tx + `","data":{"id":5}}`
	case "attach":
		f.mu.Lock()
		f.handles++
		id := 8 + f.handles
		f.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"janus": "success", "transaction": tx, "data": map[string]any{"id": id}})
		return 200, string(b)
	case "message":
		body, _ := msg["body"].(map[string]any)
		if f.onMessage != nil {
			if ans := f.onMessage(f, path, body, msg); ans != "" {
				return 200, ans
			}
		}
		return 200, `{"janus":"ack","transaction":"` + tx + `"}`
	}
	return 200, `{"janus":"success","transaction":"` + tx + `"}`
}

func (f *fakeJanus) paths(janus string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.posts {
		if janus == "" || p.Body["janus"] == janus {
			out = append(out, p.Path)
		}
	}
	return out
}

func (f *fakeJanus) lastMessage(request string) janusPost {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.posts) - 1; i >= 0; i-- {
		if body, _ := f.posts[i].Body["body"].(map[string]any); body["request"] == request {
			return f.posts[i]
		}
	}
	f.t.Fatalf("no %q message was sent", request)
	return janusPost{}
}

func testJanus(t *testing.T) (*JanusClient, *fakeJanus, *fakeX) {
	c, fx := newTestClient(t)
	f := newFakeJanus(t, fx)
	j := c.Spaces().NewJanus(JanusParams{GatewayURL: janusTestURL + "/", Token: "VIDMAN", PeriscopeUserID: "1peri", RoomID: "room1"})
	j.retryDelay = time.Millisecond
	return j, f, fx
}

func TestJanusSessionAndRequests(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()

	// Messages need a session and a handle first.
	if err := j.Leave(ctx); err == nil || !errors.Is(err, ErrSpace) {
		t.Fatalf("Leave before Attach = %v", err)
	}
	if session, err := j.Create(ctx); err != nil || session != 5 {
		t.Fatalf("Create = %d, %v", session, err)
	}
	if handle, err := j.Attach(ctx); err != nil || handle != 9 {
		t.Fatalf("Attach = %d, %v", handle, err)
	}
	if err := j.JoinAsSubscriber(ctx, []JanusStream{{Feed: 77, Mid: "0"}}); err != nil {
		t.Fatal(err)
	}

	create := f.posts[0]
	if create.Path != "" || create.Body["janus"] != "create" || create.Body["transaction"] == "" {
		t.Errorf("create = %+v", create)
	}
	if h := create.Header; h.Get("Authorization") != "VIDMAN" || h.Get("Content-Type") != "application/json" || h.Get("Cookie") != "" {
		t.Errorf("headers = %v", h)
	}
	if attach := f.posts[1]; attach.Path != "5" || attach.Body["plugin"] != "janus.plugin.videoroom" {
		t.Errorf("attach = %+v", attach)
	}
	join := f.lastMessage("join")
	if join.Path != "5/9" || join.Body["janus"] != "message" {
		t.Errorf("join went to %q as %v", join.Path, join.Body["janus"])
	}
	want := `{"room":"room1","periscope_user_id":"1peri","request":"join","ptype":"subscriber","streams":[{"feed":77,"mid":"0"}]}`
	got, _ := json.Marshal(join.Body["body"])
	spacesSameJSON(t, "join body", string(got), want)
	if _, ok := join.Body["jsep"]; ok {
		t.Error("a message without SDP carries a jsep")
	}

	// The requests of the videoroom plugin.
	for _, tc := range []struct {
		name    string
		do      func() error
		request string
		body    string
	}{
		{"CreateRoom", func() error { return j.CreateRoom(ctx, true) }, "create",
			`{"audiocodec":"opus","videocodec":"h264","transport_wide_cc_ext":true,"app_component":"audio-room","h264_profile":"42e01f","dummy_publisher":true}`},
		{"DestroyRoom", func() error { return j.DestroyRoom(ctx) }, "destroy", `{}`},
		{"JoinAsPublisher", func() error { return j.JoinAsPublisher(ctx, "") }, "join", `{"ptype":"publisher","display":"1peri"}`},
		{"Subscribe", func() error { return j.Subscribe(ctx, []JanusStream{{Feed: 1, Mid: "2"}}) }, "subscribe", `{"streams":[{"feed":1,"mid":"2"}]}`},
		{"UpdateStreams", func() error { return j.UpdateStreams(ctx, nil, []JanusStream{{Feed: 1, SubMid: "x"}}) }, "update",
			`{"subscribe":[],"unsubscribe":[{"feed":1,"sub_mid":"x"}]}`},
		{"SwitchStreams", func() error { return j.SwitchStreams(ctx, nil) }, "switch", `{"streams":[]}`},
		{"Unpublish", func() error { return j.Unpublish(ctx) }, "unpublish", `{}`},
		{"Leave", func() error { return j.Leave(ctx) }, "leave", `{}`},
	} {
		if err := tc.do(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		post := f.lastMessage(tc.request)
		got, _ := json.Marshal(post.Body["body"])
		m := map[string]any{"room": "room1", "periscope_user_id": "1peri", "request": tc.request}
		var extra map[string]any
		_ = json.Unmarshal([]byte(tc.body), &extra)
		for k, v := range extra {
			m[k] = v
		}
		w, _ := json.Marshal(m)
		spacesSameJSON(t, tc.name, string(got), string(w))
	}

	// SendSDPOffer: no `descriptions`, restart only on request.
	if err := j.SendSDPOffer(ctx, "v=0 offer", &JanusOfferOptions{StreamName: "sn", SessionUUID: "su", VidmanToken: "vt"}); err != nil {
		t.Fatal(err)
	}
	offer := f.lastMessage("configure")
	spacesSameJSON(t, "offer jsep", janusJSON(offer.Body["jsep"]), `{"type":"offer","sdp":"v=0 offer"}`)
	spacesSameJSON(t, "offer body", janusJSON(offer.Body["body"]),
		`{"room":"room1","periscope_user_id":"1peri","request":"configure","session_uuid":"su","stream_name":"sn","vidman_token":"vt"}`)
	if err := j.SendSDPOffer(ctx, "v=0 offer", &JanusOfferOptions{ICERestart: true}); err != nil {
		t.Fatal(err)
	}
	if body, _ := f.lastMessage("configure").Body["body"].(map[string]any); body["restart"] != true {
		t.Errorf("restart missing: %v", body)
	}
	if err := j.SendSDPAnswer(ctx, "v=0 answer"); err != nil {
		t.Fatal(err)
	}
	answer := f.lastMessage("start")
	spacesSameJSON(t, "answer jsep", janusJSON(answer.Body["jsep"]), `{"type":"answer","sdp":"v=0 answer"}`)
}

func janusJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestJanusErrors(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()
	if _, err := j.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Attach(ctx); err != nil {
		t.Fatal(err)
	}

	// A gateway error, and a refusal of the plugin inside a success.
	f.onMessage = func(f *fakeJanus, _ string, body map[string]any, _ map[string]any) string {
		switch body["request"] {
		case "create":
			return `{"janus":"success","plugindata":{"plugin":"janus.plugin.videoroom","data":{"videoroom":"event","error_code":427,"error":"Room 1 already exists"}}}`
		case "leave":
			return `{"janus":"error","error":{"code":458,"reason":"Session not found"}}`
		}
		return ""
	}
	err := j.CreateRoom(ctx, false)
	var apiErr *APIError
	if !errors.Is(err, ErrSpace) || !errors.As(err, &apiErr) || apiErr.Code != 427 || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("plugin error = %v", err)
	}
	err = j.Leave(ctx)
	if !errors.Is(err, ErrSpace) || !errors.As(err, &apiErr) || apiErr.Code != 458 || !strings.Contains(err.Error(), "Session not found") {
		t.Errorf("gateway error = %v", err)
	}

	// Detach and Destroy never fail.
	j.Detach(ctx)
	j.Destroy(ctx)
	if j.SessionID() != 0 {
		t.Error("Destroy left the session id")
	}
	if got := f.paths("detach"); len(got) != 1 || got[0] != "5/9" {
		t.Errorf("detach went to %v", got)
	}
	if got := f.paths("destroy"); len(got) != 1 || got[0] != "5" {
		t.Errorf("destroy went to %v", got)
	}
}

func TestJanusPollingDispatch(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()
	if _, err := j.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Attach(ctx); err != nil {
		t.Fatal(err)
	}
	sib, err := j.AttachSibling(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sib.HandleID() != 10 || sib.SessionID() != 5 {
		t.Fatalf("sibling = handle %d session %d", sib.HandleID(), sib.SessionID())
	}

	type got struct {
		name string
		v    any
	}
	var mu sync.Mutex
	var seen []got
	note := func(name string, v any) {
		mu.Lock()
		seen = append(seen, got{name, v})
		mu.Unlock()
	}
	j.OnEvent = func(e map[string]any) { note("event", getStr(e, "janus")) }
	j.OnJSEP = func(s JanusJSEP, _ map[string]any) { note("jsep", s.Type+":"+s.SDP) }
	j.OnPublisherID = func(id int64) { note("pubid", id) }
	j.OnPublishers = func(p []map[string]any) { note("publishers", len(p)) }
	j.OnAttached = func(s []map[string]any) { note("attached", len(s)) }
	sib.OnAttached = func(s []map[string]any) { note("sib-attached", len(s)) }
	sib.OnJSEP = func(s JanusJSEP, _ map[string]any) { note("sib-jsep", s.Type) }

	f.queue(
		`{"janus":"event","sender":9,"plugindata":{"data":{"videoroom":"joined","id":777,"publishers":[{"id":1},{"id":2}]}}}`,
		`{"janus":"event","sender":9,"jsep":{"type":"answer","sdp":"ANS"}}`,
		// Events of the second handle go to its callbacks, not to the main handle's.
		`{"janus":"event","sender":10,"jsep":{"type":"offer","sdp":"OFF"},"plugindata":{"data":{"videoroom":"attached","streams":[{"mid":"0"}]}}}`,
		`{"janus":"event","sender":9,"plugindata":{"data":{"videoroom":"updated","streams":[{"mid":"0"},{"mid":"1"}]}}}`,
		`{"janus":"event","sender":9,"plugindata":{"data":{"videoroom":"updated"}}}`, // no streams: nothing
	)
	j.StartPolling()
	j.StartPolling() // a second poller would steal events: a no-op

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n >= 11 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	j.Close(ctx)

	mu.Lock()
	defer mu.Unlock()
	var names []string
	for _, s := range seen {
		names = append(names, s.name)
	}
	want := []string{
		"event", "pubid", "publishers", // joined
		"event", "jsep", // answer
		"event", "sib-jsep", "sib-attached", // second handle
		"event", "attached", // main updated
		"event", // updated without streams
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("callbacks = %v\nwant %v", names, want)
	}
	if seen[1].v != int64(777) || seen[2].v != 2 || seen[4].v != "answer:ANS" || seen[6].v != "offer" || seen[9].v != 2 {
		t.Errorf("callback values = %+v", seen)
	}
	// Close stopped the poller, then detached and destroyed the session.
	if got := f.paths("detach"); len(got) != 1 || got[0] != "5/9" {
		t.Errorf("detach = %v", got)
	}
	if got := f.paths("destroy"); len(got) != 1 || got[0] != "5" {
		t.Errorf("destroy = %v", got)
	}
}

func TestJanusJSEPInHTTPAnswer(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()
	_, _ = j.Create(ctx)
	_, _ = j.Attach(ctx)
	f.onMessage = func(*fakeJanus, string, map[string]any, map[string]any) string {
		return `{"janus":"event","jsep":{"type":"answer","sdp":"INLINE"}}`
	}
	var jsep JanusJSEP
	j.OnJSEP = func(s JanusJSEP, _ map[string]any) { jsep = s }
	if err := j.SendSDPOffer(ctx, "x", nil); err != nil {
		t.Fatal(err)
	}
	if jsep.Type != "answer" || jsep.SDP != "INLINE" {
		t.Errorf("jsep = %+v", jsep)
	}
}

func TestJanusWaitForEvent(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()
	if _, err := j.WaitForEvent(ctx, time.Second); err == nil {
		t.Error("waiting without a session must fail")
	}
	_, _ = j.Create(ctx)
	_, _ = j.Attach(ctx)

	var pub int64
	j.OnPublisherID = func(id int64) { pub = id }
	f.queue(`{"janus":"event","plugindata":{"data":{"videoroom":"joined","id":4242}}}`)
	ev, err := j.WaitForEvent(ctx, 2*time.Second)
	if err != nil || getStr(ev, "plugindata", "data", "videoroom") != "joined" || pub != 4242 {
		t.Fatalf("event = %v, %v, pub %d", ev, err, pub)
	}
	// Nothing to hear: nil after the timeout, not an error.
	start := time.Now()
	ev, err = j.WaitForEvent(ctx, 50*time.Millisecond)
	if ev != nil || err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("idle wait = %v, %v after %v", ev, err, time.Since(start))
	}
}

func TestJanusPollHTTPFailure(t *testing.T) {
	j, _, fx := testJanus(t)
	ctx := context.Background()
	_, _ = j.Create(ctx)
	fx.onStatus("GET "+janusTestURL, 500, "boom")
	_, err := j.WaitForEvent(ctx, time.Second)
	var apiErr *APIError
	if !errors.Is(err, ErrSpace) || !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Errorf("err = %v", err)
	}
	fx.onStatus("GET "+janusTestURL, 200, "not json")
	if _, err := j.WaitForEvent(ctx, time.Second); !errors.Is(err, ErrSpace) {
		t.Errorf("non-JSON poll = %v", err)
	}
}

func TestJanusAudioStreams(t *testing.T) {
	got := JanusAudioStreams([]map[string]any{
		{"feed": json.Number("5"), "mid": "3"},
		{"feed_id": json.Number("6"), "feed_mid": "4"},
		{"id": json.Number("7")},
		{"mid": "9"}, // no feed
		{"feed": json.Number("0"), "id": json.Number("8"), "mid": json.Number("1")},
	})
	want := []JanusStream{{5, "3", ""}, {6, "4", ""}, {7, "0", ""}, {8, "1", ""}}
	if janusJSON(got) != janusJSON(want) {
		t.Errorf("streams = %s, want %s", janusJSON(got), janusJSON(want))
	}
}

func TestJanusListPublishers(t *testing.T) {
	j, f, _ := testJanus(t)
	ctx := context.Background()
	_, _ = j.Create(ctx)
	_, _ = j.Attach(ctx)
	f.onMessage = func(*fakeJanus, string, map[string]any, map[string]any) string {
		return `{"janus":"success","plugindata":{"data":{"videoroom":"participants","participants":[
			{"id":11,"publisher":true},{"id":12,"publisher":false},{"publisher":true},{"id":13,"publisher":true}]}}}`
	}
	got, err := j.ListPublishers(ctx)
	if err != nil || janusJSON(got) != janusJSON([]JanusStream{{11, "0", ""}, {13, "0", ""}}) {
		t.Errorf("publishers = %v, %v", got, err)
	}
}

func TestHostSession(t *testing.T) {
	c, _ := newTestClient(t)
	s := c.Spaces()
	if s.HostSession("b1") != "" {
		t.Error("unknown host session")
	}
	s.SetHostSession("https://x.com/i/spaces/b1", "host-uuid")
	if got := s.HostSession("b1"); got != "host-uuid" {
		t.Errorf("HostSession = %q", got)
	}
}

// --- going live ---

func goLiveFixture(t *testing.T) (*Spaces, *fakeJanus, *fakeX) {
	c, fx := newTestClient(t)
	spacesFakePeriscope(fx)
	f := newFakeJanus(t, fx)
	fx.on("/api/v2/createBroadcast", `{"broadcast":{"id":"b1","twitter_id":42},"access_token":"HOSTACCESS","credential":"CRED","webrtc_gw_url":"`+janusTestURL+`"}`)
	f.onMessage = func(f *fakeJanus, _ string, body map[string]any, _ map[string]any) string {
		if body["request"] == "join" {
			f.queue(`{"janus":"keepalive"}`, `{"janus":"event","sender":9,"plugindata":{"data":{"videoroom":"joined","id":777}}}`)
		}
		return ""
	}
	return c.Spaces(), f, fx
}

func TestCreateLiveSpace(t *testing.T) {
	s, f, fx := goLiveFixture(t)
	ctx := context.Background()
	created, err := s.CreateLiveSpace(ctx, "hello", SpaceSpeakersEveryone, &CreateSpaceOptions{Topics: []any{"t"}}, map[string]any{"lang": "ja"})
	if err != nil {
		t.Fatal(err)
	}
	if created.BroadcastID != "b1" {
		t.Errorf("created = %+v", created)
	}

	// The Janus part: session, handle, room, publisher, in that order,
	// authorised by the credential of the broadcast, torn down at the end.
	var steps []string
	for _, p := range f.posts {
		step, _ := p.Body["janus"].(string)
		if body, ok := p.Body["body"].(map[string]any); ok {
			step += ":" + body["request"].(string)
		}
		steps = append(steps, step)
		if p.Header.Get("Authorization") != "CRED" {
			t.Errorf("%s sent Authorization %q", step, p.Header.Get("Authorization"))
		}
	}
	want := "create,attach,message:create,message:join,detach,destroy"
	if strings.Join(steps, ",") != want {
		t.Errorf("janus steps = %v", steps)
	}
	if join := f.lastMessage("join"); join.Path != "5/9" || janusJSON(join.Body["body"]) == "" {
		t.Errorf("join = %+v", join)
	}
	if b, _ := f.lastMessage("create").Body["body"].(map[string]any); b["room"] != "b1" || b["periscope_user_id"] != "1peri" || b["dummy_publisher"] != false {
		t.Errorf("create room body = %v", b)
	}

	// publishBroadcast carries the Janus ids, then chatman registers the host.
	body, taken := spacesTake(t, fx.last("publishBroadcast").Body,
		"cookie", "accept_guests", "bit_rate", "camera_rotation", "has_location", "invitees_twitter", "locale", "lock",
		"lock_private_channels", "lat", "lng", "friend_chat", "private_chat", "enable_sparkles", "hidden")
	_ = taken
	spacesSameJSON(t, "publishBroadcast", body, `{"broadcast_id":"b1","status":"hello","topics":["t"],"conversation_controls":2,
		"mentioned_twitter_user_ids":[],"janus_publisher_id":777,"janus_room_id":"b1","webrtc_handle_id":9,"webrtc_session_id":5,"lang":"ja"}`)
	spacesSameJSON(t, "adminInvite", fx.last("admin/invite").Body, `{"broadcast_id":"b1","twitter_user_ids":["42"],"session_uuid":"","chat_token":"HOSTACCESS"}`)
	if fx.count("publishBroadcast") != 1 || fx.count("endBroadcast") != 0 {
		t.Error("expected exactly one publish and no end")
	}
}

func TestCreateLiveSpaceScheduledStaysOffline(t *testing.T) {
	s, f, fx := goLiveFixture(t)
	created, err := s.CreateLiveSpace(context.Background(), "later", SpaceSpeakersEveryone,
		&CreateSpaceOptions{ScheduledStart: time.Now().Add(time.Hour)}, nil)
	if err != nil || created == nil {
		t.Fatalf("created = %v, %v", created, err)
	}
	if len(f.posts) != 0 || fx.count("publishBroadcast") != 0 {
		t.Error("a scheduled Space must not go through the Janus flow")
	}
}

func TestGoLiveWithoutPublisherEndsBroadcast(t *testing.T) {
	old := goLiveTimeout
	goLiveTimeout = 150 * time.Millisecond
	defer func() { goLiveTimeout = old }()

	s, f, fx := goLiveFixture(t)
	f.onMessage = nil // the room never reports a publisher
	created, err := s.CreateLiveSpace(context.Background(), "hello", SpaceSpeakersEveryone, nil, nil)
	if !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "publisher id") {
		t.Fatalf("err = %v", err)
	}
	if created == nil || created.BroadcastID != "b1" {
		t.Errorf("the created space must come back with the error: %v", created)
	}
	if fx.count("publishBroadcast") != 0 {
		t.Error("published without a publisher")
	}
	spacesSameJSON(t, "endBroadcast", fx.last("endBroadcast").Body, `{"broadcast_id":"b1","cookie":"PCOOKIE"}`)
	if got := f.paths("destroy"); len(got) != 1 {
		t.Errorf("session not destroyed: %v", got)
	}
}

func TestGoLiveNeedsGateway(t *testing.T) {
	c, _ := newTestClient(t)
	err := c.Spaces().GoLive(context.Background(), &CreatedSpace{BroadcastID: "b1"}, PublishSpaceParams{})
	if !errors.Is(err, ErrSpace) {
		t.Errorf("err = %v", err)
	}
}
