package spaces

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sadewadee/twitg0/internal/jsonx"
	"golang.org/x/net/websocket"
)

// Unit tests never dial out: the live chat answers that it is unavailable
// unless a test installs a fake.
func init() {
	dialChat = func(context.Context, string) (chatConn, error) {
		return nil, errors.New("no network in tests")
	}
}

// fakeConn is an in-memory live-chat WebSocket.
type fakeConn struct {
	mu       sync.Mutex
	sent     []string
	in       chan string
	closed   bool
	deadline chan struct{}
}

func newFakeConn() *fakeConn {
	return &fakeConn{in: make(chan string, 16), deadline: make(chan struct{}, 1)}
}

func (f *fakeConn) Send(msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return io.ErrClosedPipe
	}
	f.sent = append(f.sent, msg)
	return nil
}

func (f *fakeConn) Receive() (string, error) {
	select {
	case m, ok := <-f.in:
		if !ok {
			return "", io.EOF
		}
		return m, nil
	case <-f.deadline:
		return "", errors.New("i/o timeout")
	}
}

func (f *fakeConn) SetReadDeadline(t time.Time) error {
	if !t.IsZero() {
		select {
		case f.deadline <- struct{}{}:
		default:
		}
	}
	return nil
}

func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeConn) frames(t *testing.T) []map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, s := range f.sent {
		v, err := jsonx.Decode([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		m := v.(map[string]any)
		p, _ := jsonx.Decode([]byte(m["payload"].(string)))
		m["payload"] = p
		out = append(out, m)
	}
	return out
}

func TestSpaceChatLive(t *testing.T) {
	c, fx := spacesFake(t)
	fx.On("/api/v2/accessChat", `{"endpoint":"https://chat.example","room_id":"room1","access_token":"CHATACCESS","read_only":false}`)
	ctx := context.Background()
	s := New(c)
	sp, err := s.GetSpace(ctx, spacesTestID)
	if err != nil {
		t.Fatal(err)
	}

	conn := newFakeConn()
	var dialed string
	defer func(d func(context.Context, string) (chatConn, error)) { dialChat = d }(dialChat)
	dialChat = func(_ context.Context, u string) (chatConn, error) { dialed = u; return conn, nil }

	chat, err := s.Chat(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	if dialed != "wss://chat.example/chatapi/v1/chatnow" {
		t.Fatalf("dialed %q", dialed)
	}
	open := conn.frames(t)
	if len(open) != 2 || jsonx.Int(open[0], "kind") != 3 || jsonx.Str(open[0], "payload", "access_token") != "CHATACCESS" ||
		jsonx.Int(open[1], "kind") != 2 || jsonx.Int(open[1], "payload", "kind") != 1 ||
		jsonx.Str(open[1], "payload", "body") != `{"room":"room1"}` {
		t.Fatalf("opening frames: %v", open)
	}

	conn.in <- `{"kind":3,"payload":"{}"}`
	conn.in <- `not json`
	conn.in <- `{"kind":1,"payload":"{\"body\":\"{\\\"body\\\":\\\"hello\\\"}\",\"sender\":{\"username\":\"a\"}}"}`
	conn.in <- `{"kind":2,"payload":"{\"body\":\"{\\\"type\\\":40}\"}"}`
	var got []*ChatMessage
	for m, err := range chat.Listen(ctx) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, m)
		if len(got) == 2 {
			break
		}
	}
	if got[0].Body != "hello" || got[0].Sender["username"] != "a" || got[1].Kind != "40" || got[1].Body != "" {
		t.Fatalf("messages: %+v %+v", got[0], got[1])
	}

	// A done context ends Listen with its error and leaves the socket open.
	lctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	for _, err := range chat.Listen(lctx) {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	}

	s.Proxsee.mu.Lock()
	s.Proxsee.user = map[string]any{"id": "P1", "twitter_id": "42", "twitter_screen_name": "me", "display_name": "Me"}
	s.Proxsee.mu.Unlock()
	if err := chat.Send(ctx, "hi there"); err != nil {
		t.Fatal(err)
	}
	all := conn.frames(t)
	frame := all[len(all)-1]
	if jsonx.Int(frame, "kind") != 1 || jsonx.Int(frame, "payload", "kind") != 1 || jsonx.Str(frame, "payload", "room") != "room1" ||
		jsonx.Str(frame, "payload", "lang") != "en" || jsonx.Str(frame, "payload", "sender", "user_id") != "P1" ||
		jsonx.Str(frame, "payload", "sender", "username") != "me" {
		t.Fatalf("send frame: %v", frame)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(jsonx.Str(frame, "payload", "body")), &body); err != nil {
		t.Fatal(err)
	}
	if body["body"] != "hi there" || body["type"] != float64(1) || body["remoteID"] != "P1" || body["displayName"] != "Me" ||
		body["v"] != float64(2) || len(body["uuid"].(string)) != 36 || !strings.HasSuffix(body["programDateTime"].(string), "+00:00") {
		t.Fatalf("send body: %v", body)
	}

	if err := s.Close(); err != nil || !conn.closed {
		t.Fatalf("Close: %v, closed %v", err, conn.closed)
	}
	if err := chat.Send(ctx, "x"); !errors.Is(err, ErrSpace) {
		t.Fatalf("send after close: %v", err)
	}
}

func TestSpaceChatNoLive(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	sp, _ := s.GetSpace(ctx, spacesTestID)

	// The dial fails (see init): history still works, live use says why.
	chat, err := s.Chat(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range chat.Listen(ctx) {
		if !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "no network in tests") {
			t.Fatalf("listen: %v", err)
		}
	}
	// Read-only access is refused before the socket is looked at.
	if err := chat.Send(ctx, "x"); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("send: %v", err)
	}

	// A replay offers no endpoint: nothing is dialed.
	fx.On("/api/v2/accessChat", `{"room_id":"room1","access_token":"CHATACCESS","read_only":true}`)
	if chat, err = s.Chat(ctx, sp); err != nil {
		t.Fatal(err)
	}
	for _, err := range chat.Listen(ctx) {
		if !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "history-only") {
			t.Fatalf("listen on a replay: %v", err)
		}
	}
	if err := (&SpaceChat{}).Connect(ctx); !errors.Is(err, ErrSpace) {
		t.Fatalf("connect without proxsee: %v", err)
	}
}

// The real dialer against a local WebSocket server.
func TestDialChat(t *testing.T) {
	got := make(chan string, 4)
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		for i := 0; i < 2; i++ {
			var s string
			if websocket.Message.Receive(ws, &s) != nil {
				return
			}
			got <- s
		}
		_ = websocket.Message.Send(ws, `{"kind":1,"payload":"{\"body\":\"hey\"}"}`)
	}))
	defer srv.Close()

	ch := &SpaceChat{Endpoint: srv.URL, AccessToken: "A", RoomID: "R"}
	conn, err := wsDial(context.Background(), strings.Replace(srv.URL, "http://", "ws://", 1)+"/chatapi/v1/chatnow")
	if err != nil {
		t.Fatal(err)
	}
	ch.ws = conn
	if err := conn.Send(chatFrame(map[string]any{"access_token": "A"}, 3)); err != nil {
		t.Fatal(err)
	}
	if err := conn.Send(`{}`); err != nil {
		t.Fatal(err)
	}
	if s := <-got; !strings.Contains(s, `"kind":3`) {
		t.Fatalf("server got %q", s)
	}
	for m, err := range ch.Listen(context.Background()) {
		if err != nil || m.Body != "hey" {
			t.Fatalf("%+v %v", m, err)
		}
		break
	}
	if err := ch.Close(); err != nil {
		t.Fatal(err)
	}
}
