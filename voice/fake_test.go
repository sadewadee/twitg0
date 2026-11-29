package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"github.com/sadewadee/twitg0"
)

// testAPI builds pion's API for an in-process test: loopback candidates
// only, so the two peers find each other without a network.
func testAPI(t *testing.T) *webrtc.API {
	t.Helper()
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	return webrtc.NewAPI(webrtc.WithSettingEngine(se), webrtc.WithMediaEngine(m))
}

func opusTrack(t *testing.T, id string) *webrtc.TrackLocalStaticSample {
	t.Helper()
	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, id, "twitg0")
	if err != nil {
		t.Fatal(err)
	}
	return track
}

// pump writes a 20 ms Opus-looking sample every 20 ms until the test ends.
// The payload is not valid audio; nothing decodes it.
func pump(t *testing.T, track *webrtc.TrackLocalStaticSample) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				_ = track.WriteSample(media.Sample{Data: []byte{0xfc, 0xff, 0xfe}, Duration: 20 * time.Millisecond})
			}
		}
	}()
}

// readOne waits for one RTP packet of a remote track.
func readOne(t *testing.T, track *webrtc.TrackRemote) {
	t.Helper()
	got := make(chan error, 1)
	go func() {
		_, _, err := track.ReadRTP()
		got <- err
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("ReadRTP: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no RTP arrived")
	}
}

// fakeJanus is a Janus videoroom whose SFU side is a pion peer connection:
// it answers publishers' offers and offers its own audio to subscribers,
// the same exchange X's gateway makes.
type fakeJanus struct {
	t   *testing.T
	api *webrtc.API
	*httptest.Server

	mu      sync.Mutex
	events  chan string
	posts   []post
	handles int
	// server side media
	pc       *webrtc.PeerConnection
	incoming chan *webrtc.TrackRemote
	// publishers are listed by listparticipants.
	publishers []int64
	// sfuTrack is what the SFU sends to a subscriber.
	sfuTrack *webrtc.TrackLocalStaticSample
	// failJoin answers a publisher's join with a plugin error.
	failJoin bool
}

type post struct {
	Path string
	Body map[string]any
	Auth string
}

func newFakeJanus(t *testing.T) *fakeJanus {
	f := &fakeJanus{t: t, api: testAPI(t), events: make(chan string, 64), incoming: make(chan *webrtc.TrackRemote, 4)}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.Close()
		f.mu.Lock()
		pc := f.pc
		f.mu.Unlock()
		if pc != nil {
			_ = pc.Close()
		}
	})
	return f
}

func (f *fakeJanus) url() string { return f.Server.URL + "/janus" }

func (f *fakeJanus) emit(ev map[string]any) {
	b, _ := json.Marshal(ev)
	f.events <- string(b)
}

func (f *fakeJanus) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/janus"), "/")
	if r.Method == http.MethodGet {
		select {
		case ev := <-f.events:
			io.WriteString(w, ev)
		case <-time.After(50 * time.Millisecond):
			io.WriteString(w, `{}`)
		case <-r.Context().Done():
		}
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var msg map[string]any
	_ = json.Unmarshal(raw, &msg)
	f.mu.Lock()
	f.posts = append(f.posts, post{path, msg, r.Header.Get("Authorization")})
	f.mu.Unlock()
	tx, _ := msg["transaction"].(string)
	reply := func(v map[string]any) {
		v["transaction"] = tx
		_ = json.NewEncoder(w).Encode(v)
	}
	switch msg["janus"] {
	case "create":
		reply(map[string]any{"janus": "success", "data": map[string]any{"id": 5}})
	case "attach":
		f.mu.Lock()
		f.handles++
		id := 8 + f.handles
		f.mu.Unlock()
		reply(map[string]any{"janus": "success", "data": map[string]any{"id": id}})
	case "message":
		var handle int
		fmt.Sscanf(path, "5/%d", &handle)
		body, _ := msg["body"].(map[string]any)
		jsep, _ := msg["jsep"].(map[string]any)
		if errMsg := f.message(handle, body, jsep); errMsg != "" {
			reply(map[string]any{"janus": "success", "plugindata": map[string]any{"data": map[string]any{
				"videoroom": "event", "error_code": 436, "error": errMsg}}})
			return
		}
		if body["request"] == "listparticipants" {
			var ps []any
			f.mu.Lock()
			for _, id := range f.publishers {
				ps = append(ps, map[string]any{"id": id, "publisher": true})
			}
			f.mu.Unlock()
			reply(map[string]any{"janus": "success", "plugindata": map[string]any{"data": map[string]any{"participants": ps}}})
			return
		}
		reply(map[string]any{"janus": "ack"})
	default:
		reply(map[string]any{"janus": "success"})
	}
}

func (f *fakeJanus) newSFU() *webrtc.PeerConnection {
	pc, err := f.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		f.t.Error(err)
	}
	f.mu.Lock()
	f.pc = pc
	f.mu.Unlock()
	return pc
}

func (f *fakeJanus) gather(pc *webrtc.PeerConnection, desc webrtc.SessionDescription) string {
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(desc); err != nil {
		f.t.Error(err)
	}
	<-done
	return pc.LocalDescription().SDP
}

// message plays the videoroom plugin; a non-empty return is a plugin error.
func (f *fakeJanus) message(handle int, body, jsep map[string]any) string {
	switch body["request"] {
	case "join":
		switch body["ptype"] {
		case "publisher":
			if f.failJoin {
				return "No such room"
			}
			f.emit(map[string]any{"janus": "event", "sender": handle, "plugindata": map[string]any{"data": map[string]any{"videoroom": "joined", "id": 777}}})
		case "subscriber":
			if handle != 9 || f.sfuTrack == nil {
				// The second handle of a publisher: the SFU would offer its
				// own feed; the client must not answer that on the main
				// connection, so send the offer to prove it.
				f.emit(map[string]any{"janus": "event", "sender": handle, "jsep": map[string]any{"type": "offer", "sdp": "v=0 bogus offer for the second handle"}})
				return ""
			}
			pc := f.newSFU()
			if _, err := pc.AddTrack(f.sfuTrack); err != nil {
				f.t.Error(err)
			}
			offer, err := pc.CreateOffer(nil)
			if err != nil {
				f.t.Error(err)
			}
			sdp := f.gather(pc, offer)
			f.emit(map[string]any{"janus": "event", "sender": handle, "jsep": map[string]any{"type": "offer", "sdp": sdp}})
		}
	case "configure":
		pc := f.newSFU()
		pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { f.incoming <- tr })
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: jsep["sdp"].(string)}); err != nil {
			f.t.Error(err)
		}
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			f.t.Error(err)
		}
		sdp := f.gather(pc, answer)
		f.emit(map[string]any{"janus": "event", "sender": handle, "jsep": map[string]any{"type": "answer", "sdp": sdp}})
	case "start":
		f.mu.Lock()
		pc := f.pc
		f.mu.Unlock()
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: jsep["sdp"].(string)}); err != nil {
			f.t.Error(err)
		}
	}
	return ""
}

func (f *fakeJanus) requests(request string) []post {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []post
	for _, p := range f.posts {
		if b, _ := p.Body["body"].(map[string]any); request == "" || b["request"] == request {
			if request != "" || p.Body["janus"] == "message" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (f *fakeJanus) janusCalls(kind string) []post {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []post
	for _, p := range f.posts {
		if p.Body["janus"] == kind {
			out = append(out, p)
		}
	}
	return out
}

// --- a client whose Periscope side is canned and whose Janus is real ---

// periscope is a transport that answers the Periscope and X calls of the
// Spaces facade with canned JSON, and passes the Janus gateway through to
// its httptest server.
type periscope struct {
	t     *testing.T
	janus *fakeJanus
	mu    sync.Mutex
	calls []string
	bodys []string
	// routes answers by substring of the URL; the first match wins.
	routes [][2]string
	// refuse answers these (substrings of the URL) with HTTP 500.
	refuse []string
}

func newPeriscope(t *testing.T, j *fakeJanus) (*twitg0.Spaces, *periscope) {
	p := &periscope{t: t, janus: j}
	p.routes = [][2]string{
		{"AuthenticatePeriscope", `{"data":{"authenticate_periscope":"JWT"}}`},
		{"/api/v2/loginTwitterToken", `{"cookie":"PCOOKIE","user":{"id":"1peri","twitter_id":"42"}}`},
		{"/api/v2/authorizeToken", `{"authorization_token":"GUEST"}`},
		{"/api/v2/accessChat", `{"access_token":"CHATACC","endpoint":"https://chat.test","room_id":"r"}`},
		{"audiospace/join", `{"session_uuid":"su1","can_auto_join":true}`},
		{"audiospace/stream/negotiate", `{"janus_jwt":"JJ","webrtc_gw_url":"` + j.url() + `"}`},
		{"/api/v2/reconnectHost", `{"session_uuid":"hostsu","credential":"CRED2","webrtc_gw_url":"` + j.url() + `","stream_name":"sn2","access_token":"HACC","broadcast":{"title":"Reconnected"}}`},
		{"/api/v2/", `{"ok":true}`},
		{"/api/v1/", `{"ok":true}`},
	}
	c, err := twitg0.New(twitg0.WithHTTPClient(p))
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	return c.Spaces(), p
}

func (p *periscope) Do(req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	if strings.HasPrefix(u, p.janus.Server.URL) {
		return http.DefaultClient.Do(req)
	}
	respond := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
	switch {
	case u == "https://x.com":
		return respond(fakeHomePage())
	case strings.Contains(u, "ondemand.s."):
		return respond(`x=[3],16;y=[7],16;z=[11],16`)
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	p.mu.Lock()
	p.calls = append(p.calls, u)
	p.bodys = append(p.bodys, string(body))
	p.mu.Unlock()
	for _, m := range p.refuse {
		if strings.Contains(u, m) {
			return &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"error":"no"}`)), Request: req}, nil
		}
	}
	for _, r := range p.routes {
		if strings.Contains(u, r[0]) {
			return respond(r[1])
		}
	}
	p.t.Errorf("unexpected request %s %s", req.Method, u)
	return respond(`{}`)
}

func (p *periscope) on(match, body string) {
	p.routes = append([][2]string{{match, body}}, p.routes...)
}

func (p *periscope) called(match string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for i, u := range p.calls {
		if strings.Contains(u, match) {
			out = append(out, p.bodys[i])
		}
	}
	return out
}

func (p *periscope) order() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, u := range p.calls {
		if i := strings.LastIndex(u, "/api/"); i >= 0 {
			out = append(out, u[i+len("/api/v_/"):])
		}
	}
	return strings.Join(out, " ")
}

func fakeHomePage() string {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x21, 0x47, 0x9c, 0x05}, 12))
	row := strings.Repeat("C 10 20 30 40 50 60 70 80 90 100 110 ", 16)
	var frames strings.Builder
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&frames, `<svg id="loading-x-anim-%d"><g><path d="M0"></path><path d="M 0 0 0 %s"></path></g></svg>`, i, row)
	}
	return `<html><head><meta name="twitter-site-verification" content="` + key + `"/></head><body>` +
		frames.String() + `<script>e=>e+"."+{,77:"ondemand.s",}[e]+{,77:"abc123"}</script></body></html>`
}

func bg() context.Context { return context.Background() }
