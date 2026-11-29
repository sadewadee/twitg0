package twitg0

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// The live side of a Space's chat is a WebSocket to the chat service of the
// room ({endpoint}/chatapi/v1/chatnow), speaking the Periscope chat
// protocol: JSON frames {payload, kind} whose payload is itself a JSON
// string. Kind 3 authenticates, 2 carries control events (and the join of a
// room), 1 carries chat messages.

const (
	chatKindChat    = 1
	chatKindControl = 2
	chatKindAuth    = 3

	// chatOrigin is the Origin of the handshake. The web client sends its
	// page's origin; golang.org/x/net/websocket cannot leave the header
	// out, which is what twifork's `websockets` client does.
	chatOrigin = "https://x.com"
	// chatDialTimeout bounds the TCP connect, besides the caller's ctx.
	chatDialTimeout = 30 * time.Second
)

// chatLive is the open WebSocket of a SpaceChat.
type chatLive struct {
	conn *websocket.Conn
	// wmu serialises writes: Send may run while Listen reads.
	wmu sync.Mutex
}

var (
	// chatLives holds the WebSocket of each SpaceChat that has one. The
	// SpaceChat struct is declared with the history half of the chat and
	// has no room for a connection.
	chatMu    sync.Mutex
	chatLives = map[*SpaceChat]*chatLive{}
)

func (ch *SpaceChat) live() *chatLive {
	chatMu.Lock()
	defer chatMu.Unlock()
	return chatLives[ch]
}

// chatFrame is the outer envelope of every frame. The field order is the
// one the web client sends.
type chatFrame struct {
	Payload string `json:"payload"`
	Kind    int    `json:"kind"`
}

type chatAuthPayload struct {
	AccessToken string `json:"access_token"`
}

type chatJoinPayload struct {
	Body string `json:"body"`
	Kind int    `json:"kind"`
}

type chatJoinBody struct {
	Room string `json:"room"`
}

type chatSender struct {
	UserID           string `json:"user_id"`
	TwitterID        string `json:"twitter_id"`
	Username         string `json:"username"`
	DisplayName      string `json:"display_name"`
	ParticipantIndex int    `json:"participant_index"`
}

type chatSendPayload struct {
	Kind      int        `json:"kind"`
	Room      string     `json:"room"`
	Lang      string     `json:"lang"`
	Body      string     `json:"body"`
	Sender    chatSender `json:"sender"`
	Timestamp int64      `json:"timestamp"`
}

// chatSendBody is the message itself. The keys are sorted like the web
// client's.
type chatSendBody struct {
	Body                   string          `json:"body"`
	DisplayName            string          `json:"displayName"`
	NTPForBroadcasterFrame json.RawMessage `json:"ntpForBroadcasterFrame"`
	NTPForLiveFrame        json.RawMessage `json:"ntpForLiveFrame"`
	ParticipantIndex       int             `json:"participant_index"`
	ProgramDateTime        string          `json:"programDateTime"`
	RemoteID               string          `json:"remoteID"`
	Timestamp              int64           `json:"timestamp"`
	// Type is X's numeric message type enum: 1 is a chat message. The
	// string "Chat" is rejected.
	Type     int    `json:"type"`
	Username string `json:"username"`
	UUID     string `json:"uuid"`
	V        int    `json:"v"`
}

func chatEncode(kind int, payload any) (string, error) {
	inner, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	frame, err := json.Marshal(chatFrame{Payload: string(inner), Kind: kind})
	return string(frame), err
}

func chatUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// chatISO renders a time like Python's datetime.isoformat() in UTC.
func chatISO(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return t.Format("2006-01-02T15:04:05.000000") + "+00:00"
}

// chatNTP is the NTP timestamp of a Unix time in milliseconds, scaled by
// 1e9 and written as the float the web client sends (3.9e+18, not the
// digits).
func chatNTP(ms int64) json.RawMessage {
	f := 1e9 * (float64(ms)/1000 + 2208988800)
	return json.RawMessage(strconv.FormatFloat(f, 'g', -1, 64))
}

func chatWebSocketURL(endpoint string) string {
	switch {
	case strings.HasPrefix(endpoint, "https://"):
		endpoint = "wss://" + strings.TrimPrefix(endpoint, "https://")
	case strings.HasPrefix(endpoint, "http://"):
		endpoint = "ws://" + strings.TrimPrefix(endpoint, "http://")
	}
	return endpoint + "/chatapi/v1/chatnow"
}

// Connect opens the live-chat WebSocket and joins the room of the chat.
// Listen and Send connect on their own when needed, so calling Connect is
// only useful to see a refusal up front. ctx bounds the handshake only; the
// connection lives until Close or until the ctx of a Listen ends. A chat
// that is connected already is left alone.
//
// Unlike twifork, which opens the socket inside `chat()` and reports a
// failure on the first listen() or send(), the connection is made on
// demand, so a Space that offers no live chat (a replay) costs nothing.
//
// The socket does not go through the proxy of WithProxy: x/net/websocket
// has no proxy support, and twifork's `websockets` connection does not use
// one either.
func (ch *SpaceChat) Connect(ctx context.Context) error {
	_, err := ch.connect(ctx)
	return err
}

func (ch *SpaceChat) connect(ctx context.Context) (*chatLive, error) {
	if l := ch.live(); l != nil {
		return l, nil
	}
	if ch.Endpoint == "" || ch.AccessToken == "" {
		return nil, newErr(ErrSpace, "live chat is unavailable: this Space offered no chat endpoint or access token (replays are history-only)")
	}
	cfg, err := websocket.NewConfig(chatWebSocketURL(ch.Endpoint), chatOrigin)
	if err != nil {
		return nil, newErr(ErrSpace, "live chat is unavailable: %v", err)
	}
	cfg.Dialer = &net.Dialer{Timeout: chatDialTimeout}
	conn, err := cfg.DialContext(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, newErr(ErrSpace, "live chat is unavailable because the WebSocket connection failed: %v", err)
	}
	l := &chatLive{conn: conn}
	// The chatman protocol opens with two control frames: the auth frame
	// (kind 3), then the join of the room (kind 2 wrapping a kind 1 body).
	room, _ := json.Marshal(chatJoinBody{Room: ch.RoomID})
	for _, f := range []struct {
		kind    int
		payload any
	}{
		{chatKindAuth, chatAuthPayload{AccessToken: ch.AccessToken}},
		{chatKindControl, chatJoinPayload{Body: string(room), Kind: 1}},
	} {
		if err := l.write(f.kind, f.payload); err != nil {
			_ = conn.Close()
			return nil, newErr(ErrSpace, "live chat is unavailable because the WebSocket connection failed: %v", err)
		}
	}
	chatMu.Lock()
	if other := chatLives[ch]; other != nil {
		// A concurrent Connect won; keep its connection.
		chatMu.Unlock()
		_ = conn.Close()
		return other, nil
	}
	chatLives[ch] = l
	chatMu.Unlock()
	return l, nil
}

func (l *chatLive) write(kind int, payload any) error {
	frame, err := chatEncode(kind, payload)
	if err != nil {
		return err
	}
	return l.writeRaw(frame)
}

func (l *chatLive) writeRaw(frame string) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	return websocket.Message.Send(l.conn, frame)
}

// drop forgets and closes the connection l, if it is still the current one.
func (ch *SpaceChat) drop(l *chatLive) {
	chatMu.Lock()
	if chatLives[ch] == l {
		delete(chatLives, ch)
	}
	chatMu.Unlock()
	_ = l.conn.Close()
}

// Close closes the live-chat connection, if there is one. It makes a Listen
// loop in progress end.
func (ch *SpaceChat) Close() error {
	l := ch.live()
	if l == nil {
		return nil
	}
	ch.drop(l)
	return nil
}

// Listen yields the chat messages of the room as they arrive, connecting
// first when necessary. Only chat and control frames are yielded; auth
// frames and anything that is not JSON are skipped.
//
// The sequence ends when the server closes the connection, when the loop
// breaks (the connection stays open for Send then) and, with ctx.Err() as
// the last pair, when ctx is done, which also closes the connection. Any
// other failure is yielded as the last pair too.
//
//	for msg, err := range chat.Listen(ctx) {
//		if err != nil {
//			return err
//		}
//		fmt.Println(msg.Body)
//	}
func (ch *SpaceChat) Listen(ctx context.Context) iter.Seq2[*ChatMessage, error] {
	return func(yield func(*ChatMessage, error) bool) {
		l, err := ch.connect(ctx)
		if err != nil {
			yield(nil, err)
			return
		}
		stop := context.AfterFunc(ctx, func() { ch.drop(l) })
		defer stop()
		for {
			var raw string
			if err := websocket.Message.Receive(l.conn, &raw); err != nil {
				ch.drop(l)
				switch {
				case ctx.Err() != nil:
					yield(nil, ctx.Err())
				case !errors.Is(err, io.EOF):
					yield(nil, newErr(ErrSpace, "live chat connection failed: %v", err))
				}
				return
			}
			v, err := decodeJSON([]byte(raw))
			data, ok := v.(map[string]any)
			if err != nil || !ok {
				continue
			}
			// 1 = Chat (payload and signature), 2 = Control, 3 = Auth.
			// Only the first two carry anything to show.
			if k := getInt(data, "kind"); k != chatKindChat && k != chatKindControl {
				continue
			}
			if !yield(newChatMessage(data), nil) {
				return
			}
		}
	}
}

// Send posts a chat message to the room, connecting first when necessary.
// It fails for read-only access (replays, non-participants; see
// SpaceChat.ReadOnly).
func (ch *SpaceChat) Send(ctx context.Context, text string) error {
	if ch.ReadOnly {
		return newErr(ErrSpace, "chat is read-only for this access level (replay or non-participant)")
	}
	l, err := ch.connect(ctx)
	if err != nil {
		return err
	}
	frame, err := ch.sendFrame(text, time.Now())
	if err != nil {
		return err
	}
	if err := l.writeRaw(frame); err != nil {
		ch.drop(l)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return newErr(ErrSpace, "sending chat failed: %v", err)
	}
	return nil
}

// sendFrame builds the frame the web client sends for a message: an outer
// {payload, kind: 1} whose payload is {kind: 1, room, lang, body, sender,
// timestamp} with the body, again, a JSON string.
func (ch *SpaceChat) sendFrame(text string, now time.Time) (string, error) {
	var sender chatSender
	if p := ch.proxsee; p != nil {
		sender = chatSender{
			UserID:      p.PeriscopeUserID(),
			TwitterID:   p.TwitterID(),
			Username:    p.TwitterScreenName(),
			DisplayName: p.DisplayName(),
		}
	}
	ms := now.UnixMilli()
	ntp := chatNTP(ms)
	body, err := json.Marshal(chatSendBody{
		Body:                   text,
		DisplayName:            sender.DisplayName,
		NTPForBroadcasterFrame: ntp,
		NTPForLiveFrame:        ntp,
		ProgramDateTime:        chatISO(now),
		RemoteID:               sender.UserID,
		Timestamp:              ms,
		Type:                   1,
		Username:               sender.Username,
		UUID:                   chatUUID(),
		V:                      2,
	})
	if err != nil {
		return "", err
	}
	return chatEncode(chatKindChat, chatSendPayload{
		Kind:      1,
		Room:      ch.RoomID,
		Lang:      "en",
		Body:      string(body),
		Sender:    sender,
		Timestamp: ms,
	})
}
