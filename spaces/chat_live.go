package spaces

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"time"

	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"golang.org/x/net/websocket"
)

// chatConn is the live-chat WebSocket.
type chatConn interface {
	Send(msg string) error
	Receive() (string, error)
	SetReadDeadline(t time.Time) error
	Close() error
}

type wsConn struct{ ws *websocket.Conn }

func (c wsConn) Send(msg string) error { return websocket.Message.Send(c.ws, msg) }
func (c wsConn) Receive() (string, error) {
	var s string
	err := websocket.Message.Receive(c.ws, &s)
	return s, err
}
func (c wsConn) SetReadDeadline(t time.Time) error { return c.ws.SetReadDeadline(t) }
func (c wsConn) Close() error                      { return c.ws.Close() }

// dialChat opens the live-chat WebSocket; tests replace it.
var dialChat = wsDial

func wsDial(ctx context.Context, wsURL string) (chatConn, error) {
	cfg, err := websocket.NewConfig(wsURL, "https://x.com")
	if err != nil {
		return nil, err
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	return wsConn{ws}, nil
}

// Connect resolves the chat access through proxsee (accessChat, as the
// web client does: accessChatPublic only grants read-only access) and, when
// the Space offers one, opens the live-chat WebSocket that Listen and Send
// use. A WebSocket that cannot be opened is not an error: History still
// works, and Listen and Send report why they cannot. Replays offer no
// WebSocket. Close the chat when done with it.
func (ch *SpaceChat) Connect(ctx context.Context) error {
	if ch.proxsee == nil {
		return core.NewErr(ErrSpace, "chat has no proxsee session; get it from Spaces.Chat")
	}
	data, err := ch.proxsee.AccessChat(ctx, ch.ChatToken)
	if err != nil {
		return err
	}
	ch.Endpoint = jsonx.FirstNonEmpty(jsonx.Str(data, "endpoint"), ch.Endpoint)
	ch.RoomID = jsonx.FirstNonEmpty(jsonx.Str(data, "room_id"), ch.RoomID)
	ch.AccessToken = jsonx.FirstNonEmpty(jsonx.Str(data, "access_token"), ch.AccessToken)
	ch.ReadOnly = jsonx.Bool(data, "read_only")
	ch.Raw = data
	if ch.Endpoint == "" || ch.AccessToken == "" {
		return nil
	}

	wsURL := strings.Replace(strings.Replace(ch.Endpoint, "https://", "wss://", 1), "http://", "ws://", 1) + "/chatapi/v1/chatnow"
	conn, err := dialChat(ctx, wsURL)
	if err == nil {
		// The chatman protocol opens with two control frames: auth (kind 3)
		// and a join (kind 2, Control, wrapping a Join body).
		err = conn.Send(chatFrame(map[string]any{"access_token": ch.AccessToken}, 3))
		if err == nil {
			body, _ := json.Marshal(map[string]any{"room": ch.RoomID})
			err = conn.Send(chatFrame(struct {
				Body string `json:"body"`
				Kind int    `json:"kind"`
			}{string(body), 1}, 2))
		}
		if err != nil {
			conn.Close()
		}
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if ch.ws != nil {
		ch.ws.Close()
	}
	ch.ws, ch.wsErr = nil, err
	if err == nil {
		ch.ws = conn
	}
	return nil
}

// chatFrame is an outer chatapi frame: the payload JSON-encoded as a string.
func chatFrame(payload any, kind int) string {
	p, _ := json.Marshal(payload)
	b, _ := json.Marshal(struct {
		Payload string `json:"payload"`
		Kind    int    `json:"kind"`
	}{string(p), kind})
	return string(b)
}

func (ch *SpaceChat) live(action string) (chatConn, error) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	switch {
	case ch.ws != nil:
		return ch.ws, nil
	case ch.wsErr != nil:
		return nil, fmt.Errorf("%w: %s is unavailable because the live-chat WebSocket connection failed: %w", ErrSpace, action, ch.wsErr)
	default:
		return nil, core.NewErr(ErrSpace, "%s is unavailable because this Space did not offer a live-chat WebSocket (replays are history-only)", action)
	}
}

// Listen yields the chat messages of the live WebSocket as they arrive,
// until it closes, ctx is done or the loop breaks. A failure is yielded as
// the last pair. Only chat (kind 1) and control (kind 2) frames carry
// messages; auth frames and anything that is not JSON are skipped.
func (ch *SpaceChat) Listen(ctx context.Context) iter.Seq2[*ChatMessage, error] {
	return func(yield func(*ChatMessage, error) bool) {
		conn, err := ch.live("live chat")
		if err != nil {
			yield(nil, err)
			return
		}
		// A done context unblocks the read without closing the socket.
		stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
		defer func() {
			if !stop() {
				conn.SetReadDeadline(time.Time{})
			}
		}()
		for {
			raw, err := conn.Receive()
			if err != nil {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				yield(nil, err)
				return
			}
			v, err := jsonx.Decode([]byte(raw))
			if err != nil {
				continue
			}
			m, _ := v.(map[string]any)
			if k := jsonx.Int(m, "kind"); k != 1 && k != 2 {
				continue
			}
			if !yield(newChatMessage(m), nil) {
				return
			}
		}
	}
}

// Send posts a chat message over the live WebSocket, in the shape the web
// client sends. Chat access is read-only for replays and for accounts that
// are not participants; Send then returns ErrSpace.
func (ch *SpaceChat) Send(ctx context.Context, text string) error {
	if ch.ReadOnly {
		return core.NewErr(ErrSpace, "chat is read-only for this access level (replay or non-participant)")
	}
	conn, err := ch.live("sending chat")
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	nowMS := now.UnixMilli()
	ntp := 1e9 * (float64(nowMS)/1000 + 2208988800)
	p := ch.proxsee
	sender := struct {
		UserID           string `json:"user_id"`
		TwitterID        string `json:"twitter_id"`
		Username         string `json:"username"`
		DisplayName      string `json:"display_name"`
		ParticipantIndex int    `json:"participant_index"`
	}{p.PeriscopeUserID(), p.TwitterID(), p.TwitterScreenName(), p.DisplayName(), 0}
	body, err := json.Marshal(struct {
		Body                   string  `json:"body"`
		DisplayName            string  `json:"displayName"`
		NTPForBroadcasterFrame float64 `json:"ntpForBroadcasterFrame"`
		NTPForLiveFrame        float64 `json:"ntpForLiveFrame"`
		ParticipantIndex       int     `json:"participant_index"`
		ProgramDateTime        string  `json:"programDateTime"`
		RemoteID               string  `json:"remoteID"`
		Timestamp              int64   `json:"timestamp"`
		Type                   int     `json:"type"` // 1 = Chat, a number
		Username               string  `json:"username"`
		UUID                   string  `json:"uuid"`
		V                      int     `json:"v"`
	}{text, sender.DisplayName, ntp, ntp, 0, now.Format("2006-01-02T15:04:05.000000-07:00"),
		sender.UserID, nowMS, 1, sender.Username, uuid4(), 2})
	if err != nil {
		return err
	}
	return conn.Send(chatFrame(struct {
		Kind      int    `json:"kind"`
		Room      string `json:"room"`
		Lang      string `json:"lang"`
		Body      string `json:"body"`
		Sender    any    `json:"sender"`
		Timestamp int64  `json:"timestamp"`
	}{1, ch.RoomID, "en", string(body), sender, nowMS}, 1))
}

// Close closes the live-chat WebSocket, if one is open.
func (ch *SpaceChat) Close() error {
	ch.mu.Lock()
	conn := ch.ws
	ch.ws = nil
	ch.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Close()
}

func uuid4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
