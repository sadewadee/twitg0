package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// chatServer is a chatnow endpoint: it records the frames it receives and
// sends what the test queues, then closes.
type chatServer struct {
	*httptest.Server
	mu       sync.Mutex
	received []string
	origin   string
	path     string
	// out is sent once the join frame has arrived.
	out []string
	// hold keeps the connection open after out was sent, until the client
	// goes away.
	hold   bool
	done   chan struct{}
	opened int
}

func newChatServer(t *testing.T, out []string, hold bool) *chatServer {
	cs := &chatServer{out: out, hold: hold, done: make(chan struct{}, 8)}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.mu.Lock()
		cs.origin, cs.path = r.Header.Get("Origin"), r.URL.Path
		cs.opened++
		cs.mu.Unlock()
		websocket.Handler(func(ws *websocket.Conn) {
			defer func() { cs.done <- struct{}{} }()
			for i := 0; i < 2; i++ { // auth, join
				var s string
				if websocket.Message.Receive(ws, &s) != nil {
					return
				}
				cs.mu.Lock()
				cs.received = append(cs.received, s)
				cs.mu.Unlock()
			}
			for _, m := range cs.out {
				if websocket.Message.Send(ws, m) != nil {
					return
				}
			}
			for cs.hold {
				var s string
				if websocket.Message.Receive(ws, &s) != nil {
					return
				}
				cs.mu.Lock()
				cs.received = append(cs.received, s)
				cs.mu.Unlock()
			}
		}).ServeHTTP(w, r)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func (cs *chatServer) frames() []string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return append([]string(nil), cs.received...)
}

func chatTestChat(t *testing.T, endpoint string) *SpaceChat {
	c, fx := newTestClient(t)
	spacesFakePeriscope(fx)
	s := c.Spaces()
	if err := s.Proxsee.Login(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	ch := &SpaceChat{ChatToken: "CT", Endpoint: endpoint, RoomID: "room1", AccessToken: "ACC", proxsee: s.Proxsee}
	t.Cleanup(func() { _ = ch.Close() })
	return ch
}

func chatPayload(t *testing.T, frame string) (kind int, payload map[string]any) {
	t.Helper()
	var outer struct {
		Payload string `json:"payload"`
		Kind    int    `json:"kind"`
	}
	if err := json.Unmarshal([]byte(frame), &outer); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	if err := json.Unmarshal([]byte(outer.Payload), &payload); err != nil {
		t.Fatalf("payload %q: %v", outer.Payload, err)
	}
	return outer.Kind, payload
}

func chatInbound(kind int, body any) string {
	b, _ := json.Marshal(body)
	payload, _ := json.Marshal(map[string]any{"body": string(b), "sender": map[string]any{"username": "alice"}})
	f, _ := json.Marshal(map[string]any{"kind": kind, "payload": string(payload), "timestamp": 1700000000000})
	return string(f)
}

func TestChatListen(t *testing.T) {
	srv := newChatServer(t, []string{
		chatInbound(1, map[string]any{"body": "hello", "type": 1}),
		`this is not json`,
		`{"kind":3,"payload":"{}"}`, // auth frames are not for the reader
		`["kind",1]`,                // not an object
		chatInbound(2, map[string]any{"type": 2, "session_uuid": "su"}), // control event
		`{"kind":1,"payload":"{\"body\":\"plain\"}"}`,
	}, false)
	ch := chatTestChat(t, srv.URL)

	var got []*ChatMessage
	for msg, err := range ch.Listen(context.Background()) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, msg)
	}
	if len(got) != 3 {
		t.Fatalf("got %d messages: %+v", len(got), got)
	}
	if m := got[0]; m.Body != "hello" || m.Kind != "1" || m.Sender["username"] != "alice" || m.Timestamp != 1700000000000 {
		t.Errorf("message = %+v", m)
	}
	if m := got[1]; m.Body != "" || m.Kind != "2" || m.SessionUUID != "su" {
		t.Errorf("event = %+v", m)
	}
	if m := got[2]; m.Body != "plain" || m.Kind != "text" {
		t.Errorf("plain = %+v", m)
	}

	// The server sees the web client's two opening frames, in order.
	frames := srv.frames()
	if len(frames) != 2 {
		t.Fatalf("frames = %q", frames)
	}
	if frames[0] != `{"payload":"{\"access_token\":\"ACC\"}","kind":3}` {
		t.Errorf("auth frame = %s", frames[0])
	}
	kind, payload := chatPayload(t, frames[1])
	if kind != 2 || payload["kind"] != float64(1) || payload["body"] != `{"room":"room1"}` {
		t.Errorf("join frame = %s", frames[1])
	}
	if srv.path != "/chatapi/v1/chatnow" {
		t.Errorf("path = %q", srv.path)
	}
	// After the server closed, the connection is forgotten.
	if ch.live() != nil {
		t.Error("closed connection still held")
	}
}

func TestChatSend(t *testing.T) {
	srv := newChatServer(t, nil, true)
	ch := chatTestChat(t, srv.URL)
	ctx := context.Background()
	before := time.Now().UnixMilli()
	if err := ch.Send(ctx, "héllo <world>"); err != nil {
		t.Fatal(err)
	}
	// A second message reuses the connection.
	if err := ch.Send(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.frames()) < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	frames := srv.frames()
	if len(frames) != 4 {
		t.Fatalf("frames = %q", frames)
	}
	if srv.origin != "https://x.com" {
		t.Errorf("origin = %q", srv.origin)
	}

	kind, payload := chatPayload(t, frames[2])
	if kind != 1 || payload["kind"] != float64(1) || payload["room"] != "room1" || payload["lang"] != "en" {
		t.Fatalf("send frame = %s", frames[2])
	}
	if !regexp.MustCompile(`^\{"kind":1,"room":"room1","lang":"en","body":`).MatchString(mustUnwrap(t, frames[2])) {
		t.Errorf("payload key order = %s", mustUnwrap(t, frames[2]))
	}
	sender, _ := json.Marshal(payload["sender"])
	spacesSameJSON(t, "sender", string(sender),
		`{"user_id":"1peri","twitter_id":"42","username":"gopher","display_name":"Gopher","participant_index":0}`)
	ts := int64(payload["timestamp"].(float64))
	if ts < before || ts > time.Now().UnixMilli() {
		t.Errorf("timestamp = %d", ts)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(payload["body"].(string)), &body); err != nil {
		t.Fatal(err)
	}
	if body["body"] != "héllo <world>" || body["type"] != float64(1) || body["v"] != float64(2) ||
		body["displayName"] != "Gopher" || body["remoteID"] != "1peri" || body["username"] != "gopher" ||
		body["participant_index"] != float64(0) || body["timestamp"] != payload["timestamp"] {
		t.Errorf("body = %v", body)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(body["uuid"].(string)) {
		t.Errorf("uuid = %v", body["uuid"])
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{6})?\+00:00$`).MatchString(body["programDateTime"].(string)) {
		t.Errorf("programDateTime = %v", body["programDateTime"])
	}
	// NTP stamps are floats in exponent form, as Python's repr writes them.
	if !regexp.MustCompile(`"ntpForBroadcasterFrame":\d\.\d+e\+18,"ntpForLiveFrame":\d\.\d+e\+18`).MatchString(payload["body"].(string)) {
		t.Errorf("ntp = %s", payload["body"])
	}
	if _, p2 := chatPayload(t, frames[3]); !strings.Contains(p2["body"].(string), `"body":"again"`) {
		t.Errorf("second frame = %s", frames[3])
	}
	if srv.conns() != 1 {
		t.Errorf("connections = %d, want 1", srv.conns())
	}
}

func (cs *chatServer) conns() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.opened
}

func mustUnwrap(t *testing.T, frame string) string {
	t.Helper()
	var outer struct{ Payload string }
	if err := json.Unmarshal([]byte(frame), &outer); err != nil {
		t.Fatal(err)
	}
	return outer.Payload
}

func TestChatSendRefusals(t *testing.T) {
	srv := newChatServer(t, nil, true)
	ch := chatTestChat(t, srv.URL)
	ch.ReadOnly = true
	if err := ch.Send(context.Background(), "x"); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("read-only Send = %v", err)
	}
	if len(srv.frames()) != 0 {
		t.Error("a read-only chat connected")
	}

	// A chat without endpoint (a replay) has no live side.
	for _, ch := range []*SpaceChat{{AccessToken: "a"}, {Endpoint: "http://x"}} {
		for _, err := range []error{ch.Send(context.Background(), "x"), ch.Connect(context.Background())} {
			if !errors.Is(err, ErrSpace) {
				t.Errorf("chat %+v: err = %v", ch, err)
			}
		}
		for _, err := range ch.Listen(context.Background()) {
			if !errors.Is(err, ErrSpace) {
				t.Errorf("Listen err = %v", err)
			}
		}
	}

	// A server that is not there.
	dead := newChatServer(t, nil, false)
	url := dead.URL
	dead.Close()
	ch2 := chatTestChat(t, url)
	if err := ch2.Connect(context.Background()); !errors.Is(err, ErrSpace) {
		t.Errorf("dead server: %v", err)
	}
}

func TestChatListenStopsOnCancel(t *testing.T) {
	srv := newChatServer(t, []string{chatInbound(1, map[string]any{"body": "first"})}, true)
	ch := chatTestChat(t, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bodies []string
	var last error
	for msg, err := range ch.Listen(ctx) {
		if err != nil {
			last = err
			break
		}
		bodies = append(bodies, msg.Body)
		cancel() // the connection closes and the loop ends with ctx's error
	}
	if len(bodies) != 1 || bodies[0] != "first" || !errors.Is(last, context.Canceled) {
		t.Errorf("bodies = %v, last = %v", bodies, last)
	}
	if ch.live() != nil {
		t.Error("connection still held after cancel")
	}
	select {
	case <-srv.done:
	case <-time.After(5 * time.Second):
		t.Error("the server never saw the connection close")
	}
}

func TestChatBreakKeepsConnection(t *testing.T) {
	srv := newChatServer(t, []string{chatInbound(1, map[string]any{"body": "first"})}, true)
	ch := chatTestChat(t, srv.URL)
	for range ch.Listen(context.Background()) {
		break
	}
	if ch.live() == nil {
		t.Fatal("breaking out of the loop closed the connection")
	}
	if err := ch.Send(context.Background(), "after"); err != nil {
		t.Fatal(err)
	}
	if err := ch.Close(); err != nil || ch.live() != nil {
		t.Errorf("Close = %v", err)
	}
	if err := ch.Close(); err != nil {
		t.Errorf("second Close = %v", err)
	}
}

func TestChatWebSocketURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://chat.pscp.tv":    "wss://chat.pscp.tv/chatapi/v1/chatnow",
		"http://127.0.0.1:80":     "ws://127.0.0.1:80/chatapi/v1/chatnow",
		"https://a.tv/https://b/": "wss://a.tv/https://b//chatapi/v1/chatnow",
	} {
		if got := chatWebSocketURL(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}
