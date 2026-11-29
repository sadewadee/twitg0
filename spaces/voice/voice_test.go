package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/spaces"
)

const gw = "https://janus.test/janus"

// loopback pins ICE to the loopback interface, so the tests negotiate the
// same way whatever the host's network looks like.
func loopback() *webrtc.SettingEngine {
	se := &webrtc.SettingEngine{}
	se.SetInterfaceFilter(func(name string) bool { return name == "lo" })
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	return se
}

// gateway is a fake Janus videoroom gateway whose media side is a real
// pion peer connection, so the sessions negotiate for real over loopback.
type gateway struct {
	t      *testing.T
	events chan map[string]any

	mu       sync.Mutex
	handles  int64
	pc       *webrtc.PeerConnection
	messages []map[string]any // plugin message bodies, in order
	jseps    []string         // types of the JSEPs received
	auth     []string
	gotAudio chan struct{}
	audioOne sync.Once
}

func newGateway(t *testing.T, fx *fakex.X) *gateway {
	g := &gateway{t: t, events: make(chan map[string]any, 16), handles: 2000, gotAudio: make(chan struct{})}
	t.Cleanup(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.pc != nil {
			g.pc.Close()
		}
	})
	fx.OnFunc("GET "+gw+"/1001", func(c fakex.Call) (int, string) {
		if c.Query["maxev"] != "1" {
			t.Errorf("long poll without maxev: %s", c.URL)
		}
		select {
		case ev := <-g.events:
			b, _ := json.Marshal(ev)
			return 200, string(b)
		case <-time.After(50 * time.Millisecond):
			return 200, `{"janus":"keepalive"}`
		}
	})
	fx.OnFunc("POST "+gw, func(c fakex.Call) (int, string) { return g.post(c) })
	return g
}

func (g *gateway) push(ev map[string]any) { g.events <- ev }

func (g *gateway) newPC() *webrtc.PeerConnection {
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(*loopback())).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		g.t.Fatal(err)
	}
	g.pc = pc
	return pc
}

func gather(t *testing.T, pc *webrtc.PeerConnection, desc webrtc.SessionDescription) string {
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(desc); err != nil {
		t.Error(err)
	}
	<-done
	return pc.LocalDescription().SDP
}

func (g *gateway) post(c fakex.Call) (int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auth = append(g.auth, c.Header.Get("Authorization"))
	var req map[string]any
	if err := json.Unmarshal([]byte(c.Body), &req); err != nil {
		g.t.Errorf("body: %v", err)
	}
	tx := req["transaction"]
	ok := func(extra string) (int, string) {
		return 200, fmt.Sprintf(`{"janus":"success","transaction":%q%s}`, tx, extra)
	}
	path := strings.TrimPrefix(strings.SplitN(c.URL, "?", 2)[0], gw)
	switch req["janus"] {
	case "create":
		return ok(`,"data":{"id":1001}`)
	case "attach":
		g.handles++
		return ok(fmt.Sprintf(`,"data":{"id":%d}`, g.handles))
	case "detach", "destroy":
		return ok("")
	case "message":
	default:
		g.t.Errorf("unexpected janus request %v", req)
		return 200, `{"janus":"error","error":{"code":400,"reason":"bad"}}`
	}
	body := req["body"].(map[string]any)
	g.messages = append(g.messages, body)
	handle := path[strings.LastIndex(path, "/")+1:]
	jsep, _ := req["jsep"].(map[string]any)
	if jsep != nil {
		g.jseps = append(g.jseps, jsep["type"].(string))
	}
	switch body["request"] {
	case "create":
		return 200, fmt.Sprintf(`{"janus":"success","transaction":%q,"plugindata":{"data":{"error_code":427,"error":"Room already exists"}}}`, tx)
	case "join":
		if body["ptype"] == "publisher" {
			g.push(map[string]any{"janus": "event", "sender": json.Number(handle), "plugindata": map[string]any{
				"data": map[string]any{"videoroom": "joined", "id": 555, "publishers": []any{map[string]any{"id": 9}}}}})
			return 200, fmt.Sprintf(`{"janus":"ack","transaction":%q}`, tx)
		}
		if handle != "2001" {
			return 200, fmt.Sprintf(`{"janus":"ack","transaction":%q}`, tx) // the host's own-feed subscription
		}
		// A listener: the gateway offers the room's audio.
		pc := g.newPC()
		track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "room")
		if err != nil {
			g.t.Fatal(err)
		}
		if _, err := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
			g.t.Fatal(err)
		}
		pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
			if st != webrtc.PeerConnectionStateConnected {
				return
			}
			go func() {
				for i := 0; i < 200; i++ {
					if track.WriteSample(media.Sample{Data: []byte{0xf8, 0xff, 0xfe}, Duration: 20 * time.Millisecond}) != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
		})
		offer, err := pc.CreateOffer(nil)
		if err != nil {
			g.t.Fatal(err)
		}
		sdp := gather(g.t, pc, offer)
		g.push(map[string]any{"janus": "event", "sender": json.Number(handle), "jsep": map[string]any{"type": "offer", "sdp": sdp},
			"plugindata": map[string]any{"data": map[string]any{"videoroom": "attached", "streams": []any{map[string]any{"mid": "0"}}}}})
		return 200, fmt.Sprintf(`{"janus":"ack","transaction":%q}`, tx)
	case "configure":
		// A publisher's offer: answer it through the long poll.
		pc := g.newPC()
		pc.OnTrack(func(*webrtc.TrackRemote, *webrtc.RTPReceiver) { g.audioOne.Do(func() { close(g.gotAudio) }) })
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: jsep["sdp"].(string)}); err != nil {
			g.t.Error(err)
		}
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			g.t.Fatal(err)
		}
		sdp := gather(g.t, pc, answer)
		g.push(map[string]any{"janus": "event", "sender": json.Number(handle), "jsep": map[string]any{"type": "answer", "sdp": sdp}})
		return 200, fmt.Sprintf(`{"janus":"ack","transaction":%q}`, tx)
	case "start":
		if err := g.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: jsep["sdp"].(string)}); err != nil {
			g.t.Error(err)
		}
		return ok(`,"plugindata":{"data":{"videoroom":"event","started":"ok"}}`)
	case "listparticipants":
		return ok(`,"plugindata":{"data":{"participants":[{"id":555,"publisher":true},{"id":7,"publisher":false}]}}`)
	}
	return ok("")
}

func (g *gateway) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, m := range g.messages {
		out = append(out, fmt.Sprint(m["request"], "/", m["ptype"]))
	}
	return out
}

func opusTrack(t *testing.T) *webrtc.TrackLocalStaticSample {
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
	if err != nil {
		t.Fatal(err)
	}
	return track
}

func feed(track *webrtc.TrackLocalStaticSample, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(20 * time.Millisecond):
			_ = track.WriteSample(media.Sample{Data: []byte{0xf8, 0xff, 0xfe}, Duration: 20 * time.Millisecond})
		}
	}
}

func TestPublisherSession(t *testing.T) {
	c, fx := fakex.NewClient(t)
	g := newGateway(t, fx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sess := NewSession(c, SessionOptions{JanusURL: gw + "/", VidManToken: "JWT", StreamName: "room1", SessionUUID: "uuid1",
		Display: "P1", PeriscopeUserID: "P1", RoomID: "room1"})
	track := opusTrack(t)
	stop := make(chan struct{})
	defer close(stop)
	go feed(track, stop)
	if err := sess.Connect(ctx, ConnectOptions{AsPublisher: true, CreateRoom: true, AudioTrack: track, SettingEngine: loopback()}); err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)

	if sess.PublisherID != 555 || sess.Janus.SessionID != 1001 || sess.Janus.HandlerID != 2001 || sess.subscriber.HandlerID != 2002 {
		t.Fatalf("ids: publisher %d session %d handle %d sub %v", sess.PublisherID, sess.Janus.SessionID, sess.Janus.HandlerID, sess.subscriber)
	}
	select {
	case <-g.gotAudio:
	case <-time.After(10 * time.Second):
		t.Fatal("the gateway received no audio")
	}
	want := []string{"create/<nil>", "join/publisher", "join/subscriber", "configure/<nil>"}
	if got := g.requests(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
	g.mu.Lock()
	conf := g.messages[3]
	self := g.messages[2]
	auth := g.auth[0]
	g.mu.Unlock()
	if conf["room"] != "room1" || conf["periscope_user_id"] != "P1" || conf["session_uuid"] != "uuid1" ||
		conf["stream_name"] != "room1" || conf["vidman_token"] != "JWT" || conf["descriptions"] != nil {
		t.Fatalf("configure: %v", conf)
	}
	if fmt.Sprint(self["streams"]) != "[map[feed:555 mid:0]]" {
		t.Fatalf("own-feed subscription: %v", self)
	}
	if auth != "JWT" {
		t.Fatalf("Authorization %q", auth)
	}
	if got := sess.Streams(); len(got) != 1 {
		t.Fatalf("streams %v", got)
	}
	// The transceiver sends only.
	for _, tr := range sess.PC.GetTransceivers() {
		if tr.Direction() != webrtc.RTPTransceiverDirectionSendonly {
			t.Fatalf("direction %v", tr.Direction())
		}
	}
	if err := sess.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if fx.Count(`POST `+gw+`/1001/2001`) == 0 || fx.Count(`POST `+gw+`/1001`) == 0 {
		t.Fatal("no detach / destroy")
	}
}

func TestListenerSession(t *testing.T) {
	c, fx := fakex.NewClient(t)
	newGateway(t, fx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	got := make(chan *webrtc.TrackRemote, 1)
	sess := NewSession(c, SessionOptions{JanusURL: gw, VidManToken: "JWT", RoomID: "room1",
		OnAudioTrack: func(tr *webrtc.TrackRemote) { got <- tr }})
	if err := sess.Connect(ctx, ConnectOptions{SettingEngine: loopback()}); err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	select {
	case tr := <-got:
		if !strings.EqualFold(tr.Codec().MimeType, webrtc.MimeTypeOpus) {
			t.Fatalf("codec %v", tr.Codec())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no remote audio")
	}
}

func TestConnectTimesOut(t *testing.T) {
	c, fx := fakex.NewClient(t)
	defer func(d time.Duration) { negotiateTimeout = d }(negotiateTimeout)
	negotiateTimeout = 300 * time.Millisecond
	g := newGateway(t, fx)
	// A listener whose gateway never offers anything.
	fx.OnFunc("POST "+gw+"/1001/2001", func(c fakex.Call) (int, string) {
		var req map[string]any
		_ = json.Unmarshal([]byte(c.Body), &req)
		if req["janus"] == "detach" {
			return 200, `{"janus":"success"}`
		}
		if jsonx.Str(req, "body", "request") == "listparticipants" {
			return 200, `{"janus":"success","plugindata":{"data":{"participants":[]}}}`
		}
		return 200, `{"janus":"ack"}`
	})
	_ = g
	sess := NewSession(c, SessionOptions{JanusURL: gw, VidManToken: "JWT"})
	err := sess.Connect(context.Background(), ConnectOptions{SettingEngine: loopback()})
	if !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "no active audio publisher") {
		t.Fatalf("want no publisher, got %v", err)
	}
	sess.Close(context.Background())

	sess = NewSession(c, SessionOptions{JanusURL: gw, VidManToken: "JWT"})
	err = sess.Connect(context.Background(), ConnectOptions{Streams: []any{map[string]any{"feed_id": 5}}, SettingEngine: loopback()})
	if !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "listener WebRTC/DTLS negotiation timed out") ||
		!strings.Contains(err.Error(), "local ICE candidates gathered") {
		t.Fatalf("want timeout, got %v", err)
	}
}

func TestJanusErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	j := NewJanusClient(c, gw, "JWT", "P1", "room1")
	if _, err := j.Message(context.Background(), map[string]any{"request": "x"}, nil); !errors.Is(err, spaces.ErrSpace) {
		t.Fatalf("message before create: %v", err)
	}
	fx.On("POST "+gw, `{"janus":"error","error":{"code":458,"reason":"No such session"}}`)
	if _, err := j.Create(context.Background()); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "[458]: No such session") {
		t.Fatalf("janus error: %v", err)
	}
	fx.OnStatus("POST "+gw, 503, `down`)
	if _, err := j.Create(context.Background()); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("http error: %v", err)
	}
	fx.On("POST "+gw, `not json`)
	if _, err := j.Create(context.Background()); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "non-JSON") {
		t.Fatalf("non-JSON: %v", err)
	}
	j.SessionID, j.HandlerID = 1, 2
	fx.On("POST "+gw+"/1/2", `{"janus":"success","plugindata":{"data":{"error_code":426,"error":"No such room"}}}`)
	if err := j.Leave(context.Background()); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "[426]: No such room") {
		t.Fatalf("plugin error: %v", err)
	}
	// Every request carries a fresh 12-character transaction.
	var body map[string]any
	_ = json.Unmarshal([]byte(fx.Last("/1/2").Body), &body)
	if tx, _ := body["transaction"].(string); len(tx) != 12 {
		t.Fatalf("transaction %q", tx)
	}
}

func TestHandleEvent(t *testing.T) {
	j := &JanusClient{}
	var raw, jsep int
	var pid int64
	var pubs, streams []any
	j.OnRawEvent = func(map[string]any) { raw++ }
	j.OnJSEP = func(map[string]any, map[string]any) { jsep++ }
	j.OnPublisherID = func(id int64) { pid = id }
	j.OnPublishers = func(p []any) { pubs = p }
	j.OnAttached = func(s []any) { streams = s }
	ev := func(s string) map[string]any {
		v, err := jsonx.Decode([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	j.HandleEvent(ev(`{"jsep":{"type":"offer","sdp":"x"},"plugindata":{"data":{"videoroom":"joined","id":77,"publishers":[{"id":1}]}}}`))
	j.HandleEvent(ev(`{"plugindata":{"data":{"videoroom":"updated","streams":[{"mid":"0"}]}}}`))
	if raw != 2 || jsep != 1 || pid != 77 || len(pubs) != 1 || len(streams) != 1 {
		t.Fatalf("raw %d jsep %d pid %d pubs %v streams %v", raw, jsep, pid, pubs, streams)
	}
}

func TestNormalizeAudioStreams(t *testing.T) {
	v, _ := jsonx.Decode([]byte(`[{"feed":1},{"feed_id":2,"feed_mid":"3"},{"id":4,"mid":0},{"mid":"1"},{"feed":0,"id":5,"mid":"0"}]`))
	got := fmt.Sprint(NormalizeAudioStreams(v.([]any)))
	if got != "[map[feed:1 mid:0] map[feed:2 mid:3] map[feed:4 mid:0] map[feed:5 mid:0]]" {
		t.Fatal(got)
	}
}

// --- the Spaces-level calls ---

func spacesFake(t *testing.T) (*twitg0.Client, *fakex.X, *spaces.Spaces) {
	c, fx := fakex.NewClient(t)
	fx.On("proxsee-cf.pscp.tv/api/v2/", `{"ok":true}`)
	fx.On("guest-cf.pscp.tv/api/v1/", `{"ok":true}`)
	fx.On("AuthenticatePeriscope", `{"data":{"authenticate_periscope":"JWT0"}}`)
	fx.On("/api/v2/loginTwitterToken", `{"cookie":"PCOOKIE","user":{"id":"P1","twitter_id":"42","twitter_screen_name":"me","display_name":"Me"}}`)
	fx.On("/api/v2/authorizeToken", `{"authorization_token":"GUEST"}`)
	fx.On("/api/v2/accessChat", `{"endpoint":"https://chat.example","room_id":"room1","access_token":"CHATACCESS"}`)
	fx.On("live_video_stream/status/28_99", `{"chatToken":"RAWCHAT","source":{}}`)
	fx.On("/api/v1/audiospace/join", `{"session_uuid":"uuid1"}`)
	fx.On("/api/v1/audiospace/stream/negotiate", `{"janus_jwt":"JWT","webrtc_gw_url":"`+gw+`"}`)
	return c, fx, spaces.New(c)
}

var testSpace = &spaces.Space{ID: "1DXGydznBYWKM", MediaKey: "28_99"}

func TestSpeak(t *testing.T) {
	_, fx, sp := spacesFake(t)
	newGateway(t, fx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := Speak(ctx, sp, testSpace, SpeakOptions{SettingEngine: loopback()}); !errors.Is(err, spaces.ErrSpace) {
		t.Fatalf("no track: %v", err)
	}
	track := opusTrack(t)
	sess, err := Speak(ctx, sp, testSpace, SpeakOptions{OnAudioTrack: func(*Session) webrtc.TrackLocal { return track }, SettingEngine: loopback()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if sess.SessionUUID != "uuid1" || sess.Display != "P1" || sess.RoomID != testSpace.ID || sess.StreamName != testSpace.ID {
		t.Fatalf("session %+v", sess.SessionOptions)
	}
	if !strings.Contains(fx.Last("audiospace/unmuteSpeaker").Body, "uuid1") || !strings.Contains(fx.Last("audiospace/stream/publish").Body, "uuid1") {
		t.Fatal("no unmute / publish")
	}

	fx.On("/api/v1/audiospace/stream/negotiate", `{}`)
	if _, err := Speak(ctx, sp, testSpace, SpeakOptions{AudioTrack: track, SessionUUID: "u2"}); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "no janus info") {
		t.Fatalf("no janus info: %v", err)
	}
}

func TestHost(t *testing.T) {
	_, fx, sp := spacesFake(t)
	newGateway(t, fx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fx.On("/api/v2/reconnectHost", `{"session_uuid":"hostuuid","access_token":"HOSTACCESS","credential":"JWT","webrtc_gw_url":"`+gw+`","stream_name":"st","broadcast":{"id":"B1","title":"Go time"}}`)
	created := &spaces.CreatedSpace{BroadcastID: "B1", Raw: map[string]any{"broadcast": map[string]any{"id": "B1"}}}
	if _, err := Host(ctx, sp, created, HostOptions{}); !errors.Is(err, spaces.ErrSpace) {
		t.Fatalf("no track: %v", err)
	}
	sess, err := Host(ctx, sp, created, HostOptions{AudioTrack: opusTrack(t), PublishExtra: map[string]any{"locale": "en"}, SettingEngine: loopback()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	if sp.HostSession("B1") != "hostuuid" || sess.StreamName != "st" || sess.RoomID != "B1" {
		t.Fatalf("host session %q, %+v", sp.HostSession("B1"), sess.SessionOptions)
	}
	var pub map[string]any
	_ = json.Unmarshal([]byte(fx.Last("/api/v2/publishBroadcast").Body), &pub)
	if pub["broadcast_id"] != "B1" || pub["status"] != "Go time" || pub["janus_publisher_id"] != float64(555) ||
		pub["janus_room_id"] != "B1" || pub["webrtc_session_id"] != float64(1001) || pub["locale"] != "en" {
		t.Fatalf("publishBroadcast: %v", pub)
	}
	if !strings.Contains(fx.Last("audiospace/unmuteSpeaker").Body, "hostuuid") {
		t.Fatal("no unmute")
	}
}

func TestListen(t *testing.T) {
	_, fx, sp := spacesFake(t)
	newGateway(t, fx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got := make(chan *webrtc.TrackRemote, 1)
	sess, err := Listen(ctx, sp, testSpace, ListenOptions{OnAudioTrack: func(tr *webrtc.TrackRemote) { got <- tr }, SettingEngine: loopback()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no remote audio")
	}

	// Every attempt fails: the last error comes back.
	fx.On("/api/v1/audiospace/join", `{}`)
	if _, err := Listen(ctx, sp, testSpace, ListenOptions{Attempts: 1}); !errors.Is(err, spaces.ErrSpace) || !strings.Contains(err.Error(), "no session_uuid") {
		t.Fatalf("want no session_uuid, got %v", err)
	}
}

func TestDefaultInterfaceFilter(t *testing.T) {
	for name, keep := range map[string]bool{
		"eth0": true, "en0": true, "wlan0": true, "wg0": true, "tun0": true, "ens5": true,
		"docker0": false, "br-1a2b3c": false, "veth9f8e": false, "virbr0": false, "cni0": false,
		"flannel.1": false, "cali123": false, "vxlan.calico": false, "kube-ipvs0": false, "lxdbr0": false,
	} {
		if DefaultInterfaceFilter(name) != keep {
			t.Errorf("DefaultInterfaceFilter(%q) = %v", name, !keep)
		}
	}
	if DefaultSettingEngine() == nil {
		t.Fatal("no default engine")
	}
}
