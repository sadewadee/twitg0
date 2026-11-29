package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/spaces"
)

// Request and long-poll timeouts of the Janus gateway.
const (
	requestTimeout = 30 * time.Second
	pollTimeout    = 35 * time.Second
)

// JanusClient is a minimal client of X's Janus gateway (the
// janus.plugin.videoroom plugin), the way the web client drives it: HTTP
// long-poll for events, transactions to match answers, and
// "Authorization: <vidManToken>" on every request. Session and handle ids
// come from data.id; plugin messages go to {url}/{session}/{handle} as
// {janus: "message", body: {room, periscope_user_id, ...}}.
//
// The callbacks are called from the long-poll goroutine (and, for OnJSEP,
// from the request that carried the JSEP); set them before StartPolling.
type JanusClient struct {
	JanusURL        string
	VidManToken     string
	PeriscopeUserID string
	RoomID          string
	// SessionID and HandlerID are 0 until Create and Attach.
	SessionID int64
	HandlerID int64

	// OnJSEP receives a JSEP (an SDP offer or answer) and the event or
	// response that carried it.
	OnJSEP func(jsep, event map[string]any)
	// OnPublisherID receives this handle's publisher id once it joined.
	OnPublisherID func(id int64)
	// OnPublishers receives the room's publishers when an event lists them.
	OnPublishers func(publishers []any)
	// OnAttached receives the streams of an attached or updated
	// subscription.
	OnAttached func(streams []any)
	// OnRawEvent sees every long-poll event first.
	OnRawEvent func(event map[string]any)

	c *twitg0.Client

	mu       sync.Mutex
	stopPoll context.CancelFunc
	pollDone chan struct{}
}

// NewJanusClient returns a client for the gateway at janusURL; c's
// transport carries the requests (the gateway takes no X cookies).
func NewJanusClient(c *twitg0.Client, janusURL, vidManToken, periscopeUserID, roomID string) *JanusClient {
	return &JanusClient{
		JanusURL:        strings.TrimRight(janusURL, "/"),
		VidManToken:     vidManToken,
		PeriscopeUserID: periscopeUserID,
		RoomID:          roomID,
		c:               c,
	}
}

func (j *JanusClient) headers() http.Header {
	h := http.Header{}
	h.Set("Authorization", j.VidManToken)
	h.Set("Content-Type", "application/json")
	return h
}

func randomTransaction() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	for i := range b {
		b[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return string(b)
}

// call makes one request to the gateway and decodes its JSON answer; a
// status >= 400 or a body that is not JSON is an ErrSpace.
func (j *JanusClient) call(ctx context.Context, method, rawURL string, body any, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	resp, err := core.From(j.c).Send(ctx, method, rawURL, j.headers(), payload, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: %s returned HTTP %d: %s", spaces.ErrSpace, rawURL, resp.StatusCode, core.Truncate(string(resp.Body), 300))
	}
	data, err := jsonx.Decode(bytes.TrimSpace(resp.Body))
	if err != nil {
		return nil, fmt.Errorf("%w: %s returned a non-JSON body: %s", spaces.ErrSpace, rawURL, core.Truncate(string(resp.Body), 300))
	}
	m, _ := data.(map[string]any)
	return m, nil
}

// Dispatch posts a Janus request to {url}/{suffix} (or the gateway root)
// with a fresh transaction unless payload has one, and fails on a Janus
// error answer.
func (j *JanusClient) Dispatch(ctx context.Context, payload map[string]any, suffix string) (map[string]any, error) {
	if _, ok := payload["transaction"]; !ok {
		payload["transaction"] = randomTransaction()
	}
	u := j.JanusURL
	if suffix != "" {
		u += "/" + suffix
	}
	resp, err := j.call(ctx, http.MethodPost, u, payload, requestTimeout)
	if err != nil {
		return nil, err
	}
	if jsonx.Str(resp, "janus") == "error" {
		return nil, fmt.Errorf("%w: Janus error [%s]: %s", spaces.ErrSpace,
			jsonx.Str(resp, "error", "code"), jsonx.Str(resp, "error", "reason"))
	}
	return resp, nil
}

// Message sends a videoroom plugin message through the attached handle,
// with jsep when it is not nil. A JSEP that comes back in the answer goes
// to OnJSEP.
func (j *JanusClient) Message(ctx context.Context, payload map[string]any, jsep map[string]any) (map[string]any, error) {
	if j.SessionID == 0 || j.HandlerID == 0 {
		return nil, fmt.Errorf("%w: Janus session/handle not created", spaces.ErrSpace)
	}
	body := map[string]any{"room": j.RoomID, "periscope_user_id": j.PeriscopeUserID}
	for k, v := range payload {
		body[k] = v
	}
	msg := map[string]any{"janus": "message", "body": body}
	if jsep != nil {
		msg["jsep"] = jsep
	}
	resp, err := j.Dispatch(ctx, msg, fmt.Sprintf("%d/%d", j.SessionID, j.HandlerID))
	if err != nil {
		return nil, err
	}
	plugin := jsonx.Map(resp, "plugindata", "data")
	if e := jsonx.Str(plugin, "error"); e != "" {
		return nil, fmt.Errorf("%w: Janus videoroom error [%s]: %s", spaces.ErrSpace, jsonx.Str(plugin, "error_code"), e)
	}
	// Depending on the gateway's timing the JSEP comes back with the
	// request instead of through the long poll.
	if rj := jsonx.Map(resp, "jsep"); len(rj) > 0 && j.OnJSEP != nil {
		j.OnJSEP(rj, resp)
	}
	return resp, nil
}

// Create creates a Janus session.
func (j *JanusClient) Create(ctx context.Context) (int64, error) {
	resp, err := j.Dispatch(ctx, map[string]any{"janus": "create"}, "")
	if err != nil {
		return 0, err
	}
	j.SessionID = jsonx.Int(resp, "data", "id")
	return j.SessionID, nil
}

// Attach attaches a videoroom handle to the session.
func (j *JanusClient) Attach(ctx context.Context) (int64, error) {
	resp, err := j.Dispatch(ctx, map[string]any{"janus": "attach", "plugin": "janus.plugin.videoroom"},
		strconv.FormatInt(j.SessionID, 10))
	if err != nil {
		return 0, err
	}
	j.HandlerID = jsonx.Int(resp, "data", "id")
	return j.HandlerID, nil
}

// CreateRoom creates the audio room.
func (j *JanusClient) CreateRoom(ctx context.Context, withDummyPublisher bool) error {
	_, err := j.Message(ctx, map[string]any{
		"request": "create", "audiocodec": "opus", "videocodec": "h264", "transport_wide_cc_ext": true,
		"app_component": "audio-room", "h264_profile": "42e01f", "dummy_publisher": withDummyPublisher,
	}, nil)
	return err
}

// DestroyRoom destroys the room.
func (j *JanusClient) DestroyRoom(ctx context.Context) error {
	_, err := j.Message(ctx, map[string]any{"request": "destroy"}, nil)
	return err
}

// JoinAsPublisher joins the room as a publisher; display defaults to the
// Periscope user id.
func (j *JanusClient) JoinAsPublisher(ctx context.Context, display string) error {
	if display == "" {
		display = j.PeriscopeUserID
	}
	_, err := j.Message(ctx, map[string]any{"request": "join", "ptype": "publisher", "display": display}, nil)
	return err
}

// JoinAsSubscriber joins the room as a subscriber of streams
// ([{feed, mid}]).
func (j *JanusClient) JoinAsSubscriber(ctx context.Context, streams []any) error {
	_, err := j.Message(ctx, map[string]any{"request": "join", "ptype": "subscriber", "streams": streams}, nil)
	return err
}

// ListParticipants returns the room's participants.
func (j *JanusClient) ListParticipants(ctx context.Context) ([]any, error) {
	resp, err := j.Message(ctx, map[string]any{"request": "listparticipants"}, nil)
	if err != nil {
		return nil, err
	}
	return jsonx.Slice(resp, "plugindata", "data", "participants"), nil
}

// Subscribe adds streams to a subscription.
func (j *JanusClient) Subscribe(ctx context.Context, streams []any) error {
	_, err := j.Message(ctx, map[string]any{"request": "subscribe", "streams": streams}, nil)
	return err
}

// UpdateStreams subscribes to and unsubscribes from streams in one go.
func (j *JanusClient) UpdateStreams(ctx context.Context, subscribe, unsubscribe []any) error {
	if subscribe == nil {
		subscribe = []any{}
	}
	if unsubscribe == nil {
		unsubscribe = []any{}
	}
	_, err := j.Message(ctx, map[string]any{"request": "update", "subscribe": subscribe, "unsubscribe": unsubscribe}, nil)
	return err
}

// SwitchStreams switches a subscription to other streams.
func (j *JanusClient) SwitchStreams(ctx context.Context, streams []any) error {
	_, err := j.Message(ctx, map[string]any{"request": "switch", "streams": streams}, nil)
	return err
}

// SendSDPOffer configures the publisher with an SDP offer. The answer
// arrives through OnJSEP. Descriptions are never sent: the gateway answers
// "Error processing SDP" when they are present.
func (j *JanusClient) SendSDPOffer(ctx context.Context, sdp, streamName, sessionUUID, vidManToken string, iceRestart bool) error {
	payload := map[string]any{
		"request": "configure", "session_uuid": sessionUUID, "stream_name": streamName, "vidman_token": vidManToken,
	}
	if iceRestart {
		payload["restart"] = true
	}
	_, err := j.Message(ctx, payload, map[string]any{"type": "offer", "sdp": sdp})
	return err
}

// SendSDPAnswer answers the gateway's SDP offer (the subscriber's start).
func (j *JanusClient) SendSDPAnswer(ctx context.Context, sdp string) (map[string]any, error) {
	return j.Message(ctx, map[string]any{"request": "start"}, map[string]any{"type": "answer", "sdp": sdp})
}

// Unpublish stops publishing.
func (j *JanusClient) Unpublish(ctx context.Context) error {
	_, err := j.Message(ctx, map[string]any{"request": "unpublish"}, nil)
	return err
}

// Leave leaves the room.
func (j *JanusClient) Leave(ctx context.Context) error {
	_, err := j.Message(ctx, map[string]any{"request": "leave"}, nil)
	return err
}

// Detach detaches the handle; failures are ignored.
func (j *JanusClient) Detach(ctx context.Context) {
	if j.SessionID != 0 && j.HandlerID != 0 {
		_, _ = j.Dispatch(ctx, map[string]any{"janus": "detach"}, fmt.Sprintf("%d/%d", j.SessionID, j.HandlerID))
	}
}

// Destroy destroys the session; failures are ignored.
func (j *JanusClient) Destroy(ctx context.Context) {
	if j.SessionID != 0 {
		_, _ = j.Dispatch(ctx, map[string]any{"janus": "destroy"}, strconv.FormatInt(j.SessionID, 10))
		j.SessionID = 0
	}
}

// --- long poll ---

// StartPolling starts the long-poll goroutine that hands the session's
// events to the callbacks, until Close.
func (j *JanusClient) StartPolling() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pollDone != nil {
		select {
		case <-j.pollDone:
		default:
			return // already running
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.stopPoll, j.pollDone = cancel, make(chan struct{})
	go j.pollLoop(ctx, j.SessionID, j.pollDone)
}

func (j *JanusClient) poll(ctx context.Context, sessionID int64, timeout time.Duration) (map[string]any, error) {
	return j.call(ctx, http.MethodGet, fmt.Sprintf("%s/%d?maxev=1", j.JanusURL, sessionID), nil, timeout)
}

func (j *JanusClient) pollLoop(ctx context.Context, sessionID int64, done chan struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		event, err := j.poll(ctx, sessionID, pollTimeout)
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		if len(event) == 0 {
			continue
		}
		// An event can carry the result of a request (the SDP answer to a
		// configure) that already got its HTTP ack: handle every event, so
		// negotiation never gets dropped.
		j.HandleEvent(event)
	}
}

// HandleEvent hands one event to the callbacks.
func (j *JanusClient) HandleEvent(event map[string]any) {
	if j.OnRawEvent != nil {
		j.OnRawEvent(event)
	}
	if jsep := jsonx.Map(event, "jsep"); len(jsep) > 0 && j.OnJSEP != nil {
		j.OnJSEP(jsep, event)
	}
	plugin := jsonx.Map(event, "plugindata", "data")
	room := jsonx.Str(plugin, "videoroom")
	if room == "joined" && j.OnPublisherID != nil {
		if id, ok := jsonx.LookupInt(plugin, "id"); ok {
			j.OnPublisherID(id)
		}
	}
	if pubs := jsonx.Slice(plugin, "publishers"); len(pubs) > 0 && j.OnPublishers != nil {
		j.OnPublishers(pubs)
	}
	if (room == "attached" || room == "updated") && j.OnAttached != nil {
		if streams := jsonx.Slice(plugin, "streams"); len(streams) > 0 {
			j.OnAttached(streams)
		}
	}
}

// WaitForEvent long-polls until an event arrives or timeout passes,
// hands it to the callbacks and returns it; nil when none came.
func (j *JanusClient) WaitForEvent(ctx context.Context, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		event, err := j.poll(ctx, j.SessionID, min(pollTimeout, time.Until(deadline)+time.Second))
		if err != nil {
			return nil, err
		}
		if len(event) == 0 {
			continue
		}
		j.HandleEvent(event)
		return event, nil
	}
	return nil, nil
}

// Close stops the long poll, then detaches the handle and destroys the
// session.
func (j *JanusClient) Close(ctx context.Context) {
	j.mu.Lock()
	stop, done := j.stopPoll, j.pollDone
	j.stopPoll, j.pollDone = nil, nil
	j.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
	j.Detach(ctx)
	j.Destroy(ctx)
}
