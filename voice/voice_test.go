package voice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sadewadee/twitg0"
)

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func closeLater(t *testing.T, s *Session) {
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Close(ctx)
	})
}

func TestSessionPublish(t *testing.T) {
	j := newFakeJanus(t)
	spaces, _ := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	pump(t, track)

	s := NewSession(spaces, SessionParams{
		GatewayURL: j.url(), Token: "VIDMAN", StreamName: "stream1", SessionUUID: "su9",
		PeriscopeUserID: "1peri", Display: "Dee", RoomID: "room1", API: testAPI(t),
	})
	closeLater(t, s)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	if err := s.Connect(ctx, ConnectOptions{Track: track}); err != nil {
		t.Fatal(err)
	}
	if s.PublisherID() != 777 || s.PeerConnection().ConnectionState() != webrtc.PeerConnectionStateConnected {
		t.Errorf("publisher %d, state %v", s.PublisherID(), s.PeerConnection().ConnectionState())
	}
	if s.Janus().SessionID() != 5 || s.Janus().HandleID() != 9 || s.RoomID() != "room1" || s.SessionUUID() != "su9" {
		t.Errorf("ids: %d %d", s.Janus().SessionID(), s.Janus().HandleID())
	}

	// The SFU receives our audio.
	select {
	case tr := <-j.incoming:
		if tr.Codec().MimeType != webrtc.MimeTypeOpus {
			t.Errorf("codec = %s", tr.Codec().MimeType)
		}
		readOne(t, tr)
	case <-time.After(15 * time.Second):
		t.Fatal("the SFU got no track")
	}

	// Signalling: create room not asked, join as publisher with the display
	// name, the second handle subscribes to our own feed, then the offer.
	if n := len(j.requests("create")); n != 0 {
		t.Errorf("room created without CreateRoom: %d", n)
	}
	join := j.requests("join")
	if len(join) != 2 {
		t.Fatalf("joins = %d", len(join))
	}
	b0, _ := join[0].Body["body"].(map[string]any)
	if join[0].Path != "5/9" || b0["ptype"] != "publisher" || b0["display"] != "Dee" || b0["room"] != "room1" || b0["periscope_user_id"] != "1peri" {
		t.Errorf("publisher join = %v %v", join[0].Path, b0)
	}
	b1, _ := join[1].Body["body"].(map[string]any)
	if join[1].Path != "5/10" || b1["ptype"] != "subscriber" || jsonOf(b1["streams"]) != `[{"feed":777,"mid":"0"}]` {
		t.Errorf("self subscription = %v %v", join[1].Path, b1)
	}
	cfg := j.requests("configure")
	if len(cfg) != 1 {
		t.Fatalf("configure = %d", len(cfg))
	}
	cb, _ := cfg[0].Body["body"].(map[string]any)
	if cb["stream_name"] != "stream1" || cb["session_uuid"] != "su9" || cb["vidman_token"] != "VIDMAN" || cfg[0].Auth != "VIDMAN" {
		t.Errorf("configure body = %v auth %q", cb, cfg[0].Auth)
	}
	if _, has := cb["descriptions"]; has {
		t.Error("descriptions must not be sent")
	}
	jsep, _ := cfg[0].Body["jsep"].(map[string]any)
	sdp, _ := jsep["sdp"].(string)
	if jsep["type"] != "offer" || !strings.Contains(sdp, "a=sendonly") || strings.Contains(sdp, "a=sendrecv") || !strings.Contains(sdp, "a=candidate") {
		t.Errorf("offer = %v", jsep)
	}

	// Close leaves Janus, and may be repeated.
	if err := s.Close(bg()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(bg()); err != nil {
		t.Fatal(err)
	}
	if len(j.janusCalls("detach")) != 1 || len(j.janusCalls("destroy")) != 1 {
		t.Errorf("detach %d destroy %d", len(j.janusCalls("detach")), len(j.janusCalls("destroy")))
	}
	if err := s.Connect(bg(), ConnectOptions{Track: track}); err == nil {
		t.Error("Connect on a closed session")
	}
}

func TestSessionPublishCreatesRoom(t *testing.T) {
	j := newFakeJanus(t)
	spaces, _ := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	pump(t, track)
	s := NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1", API: testAPI(t)})
	closeLater(t, s)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	if err := s.Connect(ctx, ConnectOptions{Track: track, CreateRoom: true, WithDummyPublisher: true}); err != nil {
		t.Fatal(err)
	}
	create := j.requests("create")
	if len(create) != 1 {
		t.Fatalf("create = %d", len(create))
	}
	if b, _ := create[0].Body["body"].(map[string]any); b["dummy_publisher"] != true || b["app_component"] != "audio-room" {
		t.Errorf("create body = %v", b)
	}
	// Display falls back to the Periscope user id, empty for this session.
	if b, _ := j.requests("join")[0].Body["body"].(map[string]any); b["display"] != "" {
		t.Errorf("display = %v", b["display"])
	}
}

func TestSessionListen(t *testing.T) {
	j := newFakeJanus(t)
	j.sfuTrack = opusTrack(t, "sfu")
	pump(t, j.sfuTrack)
	j.publishers = []int64{777, 778}
	spaces, _ := newPeriscope(t, j)

	tracks := make(chan *webrtc.TrackRemote, 1)
	s := NewSession(spaces, SessionParams{
		GatewayURL: j.url(), Token: "VIDMAN", RoomID: "room1", PeriscopeUserID: "1peri", API: testAPI(t),
		OnTrack: func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { tracks <- tr },
	})
	closeLater(t, s)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	if err := s.Connect(ctx, ConnectOptions{Mode: ModeListen}); err != nil {
		t.Fatal(err)
	}
	select {
	case tr := <-tracks:
		if tr.Kind() != webrtc.RTPCodecTypeAudio {
			t.Errorf("kind = %v", tr.Kind())
		}
		readOne(t, tr)
		if s.RemoteTrack() != tr {
			t.Error("RemoteTrack differs from the OnTrack track")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no track arrived")
	}

	// The room was asked for its publishers, all of them subscribed to,
	// the offer answered with `start`.
	if len(j.requests("listparticipants")) != 1 {
		t.Error("participants not listed")
	}
	join := j.requests("join")
	if len(join) != 1 {
		t.Fatalf("joins = %d", len(join))
	}
	b, _ := join[0].Body["body"].(map[string]any)
	if b["ptype"] != "subscriber" || jsonOf(b["streams"]) != `[{"feed":777,"mid":"0"},{"feed":778,"mid":"0"}]` {
		t.Errorf("join = %v", b)
	}
	start := j.requests("start")
	if len(start) != 1 {
		t.Fatalf("start = %d", len(start))
	}
	jsep, _ := start[0].Body["jsep"].(map[string]any)
	if jsep["type"] != "answer" || !strings.Contains(jsep["sdp"].(string), "a=recvonly") {
		t.Errorf("answer = %v", jsep)
	}
	if s.PublisherID() != 0 {
		t.Error("a listener has no publisher id")
	}
}

func TestSessionListenGivenStreams(t *testing.T) {
	j := newFakeJanus(t)
	j.sfuTrack = opusTrack(t, "sfu")
	pump(t, j.sfuTrack)
	spaces, _ := newPeriscope(t, j)
	s := NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1", API: testAPI(t)})
	closeLater(t, s)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	streams := twitg0.JanusAudioStreams([]map[string]any{{"feed": json.Number("31"), "mid": "2"}, {"nofeed": true}})
	if err := s.Connect(ctx, ConnectOptions{Mode: ModeListen, Streams: streams}); err != nil {
		t.Fatal(err)
	}
	if len(j.requests("listparticipants")) != 0 {
		t.Error("asked for participants although streams were given")
	}
	b, _ := j.requests("join")[0].Body["body"].(map[string]any)
	if jsonOf(b["streams"]) != `[{"feed":31,"mid":"2"}]` {
		t.Errorf("streams = %v", b["streams"])
	}
}

func TestSessionConnectFailures(t *testing.T) {
	j := newFakeJanus(t)
	spaces, _ := newPeriscope(t, j)
	ctx := bg()

	// No publisher in the room: ErrSpace, and Janus is left again.
	s := NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1", API: testAPI(t)})
	err := s.Connect(ctx, ConnectOptions{Mode: ModeListen})
	if !errors.Is(err, twitg0.ErrSpace) || !strings.Contains(err.Error(), "no active audio publisher") {
		t.Errorf("empty room: %v", err)
	}
	if len(j.janusCalls("destroy")) != 1 {
		t.Error("the failed session was not destroyed")
	}

	// A publisher without a track.
	s = NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1"})
	if err := s.Connect(ctx, ConnectOptions{}); err == nil || strings.Contains(err.Error(), "space error") {
		t.Errorf("no track: %v", err)
	}

	// The room refuses the join.
	j.failJoin = true
	s = NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1", API: testAPI(t)})
	err = s.Connect(ctx, ConnectOptions{Track: opusTrack(t, "m")})
	var apiErr *twitg0.APIError
	if !errors.Is(err, twitg0.ErrSpace) || !errors.As(err, &apiErr) || apiErr.Code != 436 {
		t.Errorf("refused join: %v", err)
	}
	if len(j.janusCalls("destroy")) != 2 {
		t.Error("the refused session was not destroyed")
	}

	// A cancelled context stops the connect.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	s = NewSession(spaces, SessionParams{GatewayURL: j.url(), Token: "T", RoomID: "room1", API: testAPI(t)})
	if err := s.Connect(cctx, ConnectOptions{Track: opusTrack(t, "m")}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestRoomExists(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.New("Janus videoroom error [427]: whatever"), true},
		{errors.New("Room 5 Already Exists"), true},
		{&twitg0.APIError{Kind: twitg0.ErrSpace, Code: 427}, true},
		{errors.New("Janus videoroom error [436]: No such room"), false},
	} {
		if got := roomExists(tc.err); got != tc.want {
			t.Errorf("roomExists(%v) = %v", tc.err, got)
		}
	}
}

// --- facade ---

func TestHost(t *testing.T) {
	j := newFakeJanus(t)
	spaces, p := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	pump(t, track)
	created := &twitg0.CreatedSpace{
		BroadcastID: "b1", AccessToken: "OLDACC", Credential: "CRED1", WebRTCGatewayURL: "http://elsewhere.invalid/janus", StreamName: "sn1",
		Raw: map[string]any{"broadcast": map[string]any{"id": "b1", "title": "Original"}, "access_token": "OLDACC",
			"credential": "CRED1", "webrtc_gw_url": "http://elsewhere.invalid/janus", "stream_name": "sn1"},
	}
	if _, err := Host(bg(), spaces, nil, track, nil); err == nil {
		t.Error("nil created space")
	}
	if _, err := Host(bg(), spaces, created, nil, nil); err == nil {
		t.Error("no track")
	}

	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	s, err := Host(ctx, spaces, created, track, &HostOptions{API: testAPI(t), PublishExtra: map[string]any{"lang": "ja"}})
	if err != nil {
		t.Fatal(err)
	}
	closeLater(t, s)

	// The reconnect answer wins over createBroadcast: new gateway
	// credentials, stream name and chat token; the host session is kept.
	if got := spaces.HostSession("b1"); got != "hostsu" {
		t.Errorf("HostSession = %q", got)
	}
	if s.SessionUUID() != "hostsu" || s.RoomID() != "b1" {
		t.Errorf("session = %q room %q", s.SessionUUID(), s.RoomID())
	}
	create := j.requests("create")
	if len(create) != 1 {
		t.Fatalf("host must create the room: %d", len(create))
	}
	if create[0].Auth != "CRED2" {
		t.Errorf("auth = %q", create[0].Auth)
	}
	cb, _ := j.requests("configure")[0].Body["body"].(map[string]any)
	if cb["stream_name"] != "sn2" || cb["session_uuid"] != "hostsu" || cb["vidman_token"] != "CRED2" {
		t.Errorf("configure = %v", cb)
	}
	if bs := p.called("reconnectHost"); len(bs) != 1 || !strings.Contains(bs[0], `"broadcast_id":"b1"`) {
		t.Errorf("reconnectHost = %v", bs)
	}

	// Re-publish with this session's ids, then unmute and announce, in
	// the order the web client does.
	pub := p.called("publishBroadcast")
	if len(pub) != 1 {
		t.Fatalf("publishBroadcast = %v", pub)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(pub[0]), &body)
	for k, want := range map[string]any{
		"broadcast_id": "b1", "status": "Reconnected", "janus_publisher_id": float64(777), "janus_room_id": "b1",
		"webrtc_handle_id": float64(9), "webrtc_session_id": float64(5), "conversation_controls": float64(0), "lang": "ja",
	} {
		if body[k] != want {
			t.Errorf("publishBroadcast[%s] = %v, want %v", k, body[k], want)
		}
	}
	if um := p.called("unmuteSpeaker"); len(um) != 1 || !strings.Contains(um[0], `"session_uuid":"hostsu"`) || !strings.Contains(um[0], `"broadcast_id":"b1"`) ||
		!strings.Contains(um[0], `"chat_token":"HACC"`) {
		t.Errorf("unmuteSpeaker = %v", um)
	}
	if ps := p.called("stream/publish"); len(ps) != 1 || !strings.Contains(ps[0], `"session_uuid":"hostsu"`) {
		t.Errorf("stream/publish = %v", ps)
	}
	order := p.order()
	if !(strings.Index(order, "reconnectHost") < strings.Index(order, "publishBroadcast") &&
		strings.Index(order, "publishBroadcast") < strings.Index(order, "unmuteSpeaker") &&
		strings.Index(order, "unmuteSpeaker") < strings.Index(order, "stream/publish")) {
		t.Errorf("order = %s", order)
	}
}

func TestHostBestEffortRefusals(t *testing.T) {
	j := newFakeJanus(t)
	spaces, p := newPeriscope(t, j)
	// X refuses the reconnect, the re-publish, the unmute and the stream
	// announcement: the host session still comes up on what createBroadcast
	// gave, and none of it is an error.
	p.refuse = []string{"reconnectHost", "publishBroadcast", "unmuteSpeaker", "stream/publish"}
	track := opusTrack(t, "mic")
	pump(t, track)
	created := &twitg0.CreatedSpace{BroadcastID: "b1", Raw: map[string]any{
		"credential": "CRED1", "webrtc_gw_url": j.url(), "access_token": "ACC", "broadcast": map[string]any{"id": "b1"}}}
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	s, err := Host(ctx, spaces, created, track, &HostOptions{API: testAPI(t)})
	if err != nil {
		t.Fatal(err)
	}
	closeLater(t, s)
	if create := j.requests("create"); len(create) != 1 || create[0].Auth != "CRED1" {
		t.Errorf("create = %v", create)
	}
	if cb, _ := j.requests("configure")[0].Body["body"].(map[string]any); cb["stream_name"] != "b1" || cb["session_uuid"] != "" {
		t.Errorf("configure = %v", cb)
	}
	if spaces.HostSession("b1") != "" {
		t.Error("a host session without uuid was recorded")
	}
	if n := len(p.called("publishBroadcast")); n != 1 {
		t.Errorf("publishBroadcast tried %d times", n)
	}
}

func TestSpeak(t *testing.T) {
	j := newFakeJanus(t)
	spaces, p := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	pump(t, track)
	space := &twitg0.Space{ID: "sp1", ChatToken: "CT"}

	if _, err := Speak(bg(), spaces, space, nil, nil); err == nil {
		t.Error("Speak without a track")
	}
	if _, err := Speak(bg(), spaces, nil, track, nil); err == nil {
		t.Error("Speak without a space")
	}

	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	var seen *Session
	s, err := Speak(ctx, spaces, space, nil, &SpeakOptions{API: testAPI(t), JoinAsAdmin: true, NoAutoJoin: true,
		TrackFunc: func(s *Session) webrtc.TrackLocal { seen = s; return track }})
	if err != nil {
		t.Fatal(err)
	}
	closeLater(t, s)
	if seen != s {
		t.Error("TrackFunc did not get the session")
	}
	if got := p.called("audiospace/join"); len(got) != 1 ||
		!strings.Contains(got[0], `"broadcast_id":"sp1"`) || !strings.Contains(got[0], `"join_as_admin":true`) || !strings.Contains(got[0], `"should_auto_join":false`) {
		t.Errorf("join = %v", got)
	}
	if got := p.called("stream/negotiate"); len(got) != 1 || !strings.Contains(got[0], `"session_uuid":"su1"`) {
		t.Errorf("negotiate = %v", got)
	}
	cfg, _ := j.requests("configure")[0].Body["body"].(map[string]any)
	if cfg["stream_name"] != "sp1" || cfg["session_uuid"] != "su1" || cfg["vidman_token"] != "JJ" {
		t.Errorf("configure = %v", cfg)
	}
	if b, _ := j.requests("join")[0].Body["body"].(map[string]any); b["room"] != "sp1" || b["display"] != "1peri" {
		t.Errorf("join = %v", b)
	}
	if um := p.called("unmuteSpeaker"); len(um) != 1 || !strings.Contains(um[0], `"broadcast_id":"sp1"`) {
		t.Errorf("unmute = %v", um)
	}
	if len(p.called("stream/publish")) != 1 {
		t.Error("stream not announced")
	}
}

func TestSpeakReusesSession(t *testing.T) {
	j := newFakeJanus(t)
	spaces, p := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	pump(t, track)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	// What RequestToSpeak leaves behind: chatman carries the Space's token.
	if err := spaces.Chatman.Initialize(ctx, "CHATACC"); err != nil {
		t.Fatal(err)
	}
	s, err := Speak(ctx, spaces, &twitg0.Space{ID: "sp1", ChatToken: "CT"}, track, &SpeakOptions{API: testAPI(t), SessionUUID: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	closeLater(t, s)
	if len(p.called("audiospace/join")) != 0 || len(p.called("accessChat")) != 0 {
		t.Error("joined again although a session was given")
	}
	if got := p.called("stream/negotiate"); len(got) != 1 || !strings.Contains(got[0], `"session_uuid":"approved"`) {
		t.Errorf("negotiate = %v", got)
	}
	if s.SessionUUID() != "approved" {
		t.Errorf("uuid = %q", s.SessionUUID())
	}
}

func TestSpeakNeedsSessionAndJanus(t *testing.T) {
	j := newFakeJanus(t)
	spaces, p := newPeriscope(t, j)
	track := opusTrack(t, "mic")
	space := &twitg0.Space{ID: "sp1", ChatToken: "CT"}

	p.on("audiospace/join", `{"can_auto_join":true}`)
	if _, err := Speak(bg(), spaces, space, track, nil); !errors.Is(err, twitg0.ErrSpace) || !strings.Contains(err.Error(), "session_uuid") {
		t.Errorf("no session_uuid: %v", err)
	}
	p.on("audiospace/join", `{"session_uuid":"su1"}`)
	p.on("audiospace/stream/negotiate", `{"janus_jwt":"JJ"}`)
	if _, err := Speak(bg(), spaces, space, track, nil); !errors.Is(err, twitg0.ErrSpace) || !strings.Contains(err.Error(), "janus info") {
		t.Errorf("no gateway: %v", err)
	}
	// camelCase names are accepted.
	p.on("audiospace/stream/negotiate", `{"janusJwt":"JJ","webrtcGwUrl":"`+j.url()+`"}`)
	gw, tok := janusInfo(map[string]any{"janusJwt": "JJ", "webrtcGwUrl": "U"})
	if gw != "U" || tok != "JJ" {
		t.Errorf("janusInfo = %q %q", gw, tok)
	}
}

func TestListen(t *testing.T) {
	j := newFakeJanus(t)
	j.sfuTrack = opusTrack(t, "sfu")
	pump(t, j.sfuTrack)
	j.publishers = []int64{777}
	spaces, p := newPeriscope(t, j)
	space := &twitg0.Space{ID: "sp1", ChatToken: "CT"}

	tracks := make(chan *webrtc.TrackRemote, 1)
	ctx, cancel := context.WithTimeout(bg(), 30*time.Second)
	defer cancel()
	s, err := Listen(ctx, spaces, space, &ListenOptions{API: testAPI(t),
		OnTrack: func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { tracks <- tr }})
	if err != nil {
		t.Fatal(err)
	}
	closeLater(t, s)
	select {
	case tr := <-tracks:
		readOne(t, tr)
	case <-time.After(15 * time.Second):
		t.Fatal("no track")
	}
	if got := p.called("audiospace/join"); len(got) != 1 || !strings.Contains(got[0], `"join_as_admin":false`) || !strings.Contains(got[0], `"should_auto_join":true`) {
		t.Errorf("join = %v", got)
	}
	// A listener neither unmutes nor announces a stream.
	if len(p.called("unmuteSpeaker"))+len(p.called("stream/publish"))+len(p.called("publishBroadcast")) != 0 {
		t.Error("a listener ran the speaker bookkeeping")
	}
}

func TestListenRetries(t *testing.T) {
	old := retryDelay
	retryDelay = time.Millisecond
	defer func() { retryDelay = old }()

	j := newFakeJanus(t) // no publishers: every attempt fails
	spaces, p := newPeriscope(t, j)
	space := &twitg0.Space{ID: "sp1", ChatToken: "CT"}
	_, err := Listen(bg(), spaces, space, &ListenOptions{API: testAPI(t), Attempts: 2})
	if !errors.Is(err, twitg0.ErrSpace) || !strings.Contains(err.Error(), "no active audio publisher") {
		t.Fatalf("err = %v", err)
	}
	if n := len(p.called("audiospace/join")); n != 2 {
		t.Errorf("joined %d times, want 2 attempts", n)
	}
	if n := len(j.janusCalls("destroy")); n != 2 {
		t.Errorf("destroyed %d sessions, want 2", n)
	}

	// A cancelled context ends the retries at once.
	ctx, cancel := context.WithCancel(bg())
	cancel()
	if _, err := Listen(ctx, spaces, space, &ListenOptions{Attempts: 5}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if _, err := Listen(bg(), spaces, nil, nil); err == nil {
		t.Error("nil space")
	}
}
