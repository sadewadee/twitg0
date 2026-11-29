package twitg0

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The audio of a Space runs through a Janus WebRTC gateway (its videoroom
// plugin). The signalling is plain HTTP and JSON and lives here; the media
// itself needs a WebRTC stack and lives in the voice sub-package, which
// drives a JanusClient.

const (
	// janusTimeout bounds one signalling request.
	janusTimeout = 30 * time.Second
	// janusPollTimeout bounds one long poll: the gateway answers with a
	// keepalive after 30 seconds without events.
	janusPollTimeout = 35 * time.Second

	janusTransactionChars = "abcdefghijklmnopqrstuvwxyz0123456789"
)

func janusTransaction() string {
	b := make([]byte, 12)
	for i := range b {
		b[i] = janusTransactionChars[rand.IntN(len(janusTransactionChars))]
	}
	return string(b)
}

// JanusParams addresses a videoroom on X's Janus gateway.
type JanusParams struct {
	// GatewayURL is the webrtc_gw_url of a created broadcast
	// (CreatedSpace.WebRTCGatewayURL) or of ChatmanAPI.NegotiateStream.
	GatewayURL string
	// Token is the credential that comes with the URL (the "vidman
	// token": CreatedSpace.Credential, or janus_jwt). It is sent as the
	// Authorization header of every request.
	Token string
	// PeriscopeUserID is ProxseeAPI.PeriscopeUserID of the account.
	PeriscopeUserID string
	// RoomID is the id of the Space.
	RoomID string
}

// JanusJSEP is a session description travelling through Janus.
type JanusJSEP struct {
	Type string // "offer" or "answer"
	SDP  string
}

// JanusStream names a stream of a videoroom, in the shape the subscriber
// requests take. Empty fields are left out of the request.
type JanusStream struct {
	Feed   int64  `json:"feed,omitempty"` // publisher id
	Mid    string `json:"mid,omitempty"`
	SubMid string `json:"sub_mid,omitempty"` // for SwitchStreams and unsubscribing
}

// JanusAudioStreams converts stream records as the API or Janus report them
// (feed, feed_id or id; mid or feed_mid) to the shape JoinAsSubscriber
// takes. Records without a feed are dropped; the mid defaults to "0".
func JanusAudioStreams(records []map[string]any) []JanusStream {
	var out []JanusStream
	for _, r := range records {
		var feed int64
		for _, key := range []string{"feed", "feed_id", "id"} {
			if v, ok := lookupInt(r, key); ok && v != 0 {
				feed = v
				break
			}
		}
		if feed == 0 {
			continue
		}
		out = append(out, JanusStream{Feed: feed, Mid: firstNonEmpty(getStr(r, "mid"), getStr(r, "feed_mid"), "0")})
	}
	return out
}

// JanusClient is a minimal client for the Janus gateway of a Space, bound
// to one session and one videoroom plugin handle.
//
// It mirrors the web client: every request is a POST carrying a
// transaction id and the token as Authorization; plugin messages go to
// {url}/{session}/{handle} wrapped in {janus: "message", body: {room,
// periscope_user_id, ...}}; events, among them the SDP of the gateway, come
// back through an HTTP long poll on {url}/{session}.
//
// Exactly one poller may run per session: a second one steals events. Use
// either StartPolling, which feeds the On* callbacks, or WaitForEvent.
type JanusClient struct {
	// The callbacks receive what the long poll brings in. They run on the
	// polling goroutine (OnJSEP also on the goroutine of a request whose
	// HTTP answer carries the SDP), so they must not block for long and
	// must not call Close. Set them before the first request.

	// OnJSEP receives a session description of the gateway together with
	// the event that carried it.
	OnJSEP func(jsep JanusJSEP, event map[string]any)
	// OnPublisherID receives the publisher id the room answers a
	// JoinAsPublisher with.
	OnPublisherID func(id int64)
	// OnPublishers receives the publishers of the room whenever an event
	// lists them.
	OnPublishers func(publishers []map[string]any)
	// OnAttached receives the streams of a subscription once it is
	// attached or updated.
	OnAttached func(streams []map[string]any)
	// OnEvent receives every event of the session as it is, before the
	// callbacks above, including the events of sibling handles.
	OnEvent func(event map[string]any)

	c *Client
	p JanusParams

	mu        sync.Mutex
	sessionID int64
	handleID  int64
	// siblings are the other handles of this session, by handle id, see
	// AttachSibling.
	siblings map[int64]*JanusClient
	stopPoll context.CancelFunc
	pollDone chan struct{}
	// retryDelay is the pause after a failed long poll.
	retryDelay time.Duration
}

// NewJanus returns a client for a videoroom of X's Janus gateway. Nothing
// is sent until Create.
func (s *Spaces) NewJanus(p JanusParams) *JanusClient {
	p.GatewayURL = strings.TrimRight(p.GatewayURL, "/")
	return &JanusClient{c: s.c, p: p, retryDelay: time.Second}
}

// Params returns the address the client was made for.
func (j *JanusClient) Params() JanusParams { return j.p }

// SessionID is the id of the Janus session, 0 before Create and after
// Destroy.
func (j *JanusClient) SessionID() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.sessionID
}

// HandleID is the id of the videoroom plugin handle, 0 before Attach.
func (j *JanusClient) HandleID() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.handleID
}

func (j *JanusClient) header() http.Header {
	h := http.Header{}
	h.Set("Authorization", j.p.Token)
	h.Set("Content-Type", "application/json")
	return h
}

// janusError turns a refusal of the gateway or of the videoroom plugin into
// an ErrSpace carrying its code.
func janusError(what string, code any, reason string) error {
	e := newErr(ErrSpace, "%s [%s]: %s", what, getStr([]any{code}, 0), reason)
	e.Code = int(getInt([]any{code}, 0))
	return e
}

// dispatch posts a request to the gateway, at the URL of the session or
// handle named by suffix.
func (j *JanusClient) dispatch(ctx context.Context, payload vars, suffix string) (map[string]any, error) {
	u := j.p.GatewayURL
	if suffix != "" {
		u += "/" + suffix
	}
	ctx, cancel := context.WithTimeout(ctx, janusTimeout)
	defer cancel()
	// The same answer also shows up as an event of the long poll under
	// this transaction id; nothing waits for that copy.
	resp, err := j.c.spacesPostJSON(ctx, u, j.header(), merge(vars{"transaction": janusTransaction()}, payload))
	if err != nil {
		return nil, err
	}
	if getStr(resp, "janus") == "error" {
		return nil, janusError("Janus error", dig(resp, "error", "code"), getStr(resp, "error", "reason"))
	}
	return resp, nil
}

// message sends a videoroom request through the attached handle.
func (j *JanusClient) message(ctx context.Context, payload vars, jsep *JanusJSEP) (map[string]any, error) {
	session, handle := j.SessionID(), j.HandleID()
	if session == 0 || handle == 0 {
		return nil, newErr(ErrSpace, "the Janus session or handle is not created")
	}
	msg := vars{
		"janus": "message",
		"body":  merge(vars{"room": j.p.RoomID, "periscope_user_id": j.p.PeriscopeUserID}, payload),
	}
	if jsep != nil {
		msg["jsep"] = vars{"type": jsep.Type, "sdp": jsep.SDP}
	}
	resp, err := j.dispatch(ctx, msg, fmt.Sprintf("%d/%d", session, handle))
	if err != nil {
		return nil, err
	}
	plugin := getMap(resp, "plugindata", "data")
	if !isEmpty(plugin["error"]) {
		return nil, janusError("Janus videoroom error", plugin["error_code"], getStr(plugin, "error"))
	}
	// Depending on the gateway's timing the SDP can ride this HTTP answer
	// instead of arriving through the long poll.
	if answer := janusJSEP(resp); answer != nil && j.OnJSEP != nil {
		j.OnJSEP(*answer, resp)
	}
	return resp, nil
}

func janusJSEP(event map[string]any) *JanusJSEP {
	jsep := getMap(event, "jsep")
	if len(jsep) == 0 {
		return nil
	}
	return &JanusJSEP{Type: getStr(jsep, "type"), SDP: getStr(jsep, "sdp")}
}

// Create opens the Janus session and returns its id.
func (j *JanusClient) Create(ctx context.Context) (int64, error) {
	resp, err := j.dispatch(ctx, vars{"janus": "create"}, "")
	if err != nil {
		return 0, err
	}
	// X's gateway wrapper reports ids under data.id.
	id, ok := lookupInt(resp, "data", "id")
	if !ok {
		return 0, newErr(ErrSpace, "Janus create returned no session id: %s", spacesBrief(resp))
	}
	j.mu.Lock()
	j.sessionID = id
	j.mu.Unlock()
	return id, nil
}

// Attach attaches a videoroom plugin handle to the session and returns its
// id.
func (j *JanusClient) Attach(ctx context.Context) (int64, error) {
	session := j.SessionID()
	if session == 0 {
		return 0, newErr(ErrSpace, "the Janus session is not created")
	}
	resp, err := j.dispatch(ctx, vars{"janus": "attach", "plugin": "janus.plugin.videoroom"}, fmt.Sprint(session))
	if err != nil {
		return 0, err
	}
	id, ok := lookupInt(resp, "data", "id")
	if !ok {
		return 0, newErr(ErrSpace, "Janus attach returned no handle id: %s", spacesBrief(resp))
	}
	j.mu.Lock()
	j.handleID = id
	j.mu.Unlock()
	return id, nil
}

// AttachSibling attaches a second videoroom handle to the same session and
// returns a client bound to it.
//
// The sibling never polls: a session has one long poll, the one of the
// client it was created on, which hands the events of the sibling's handle
// (told apart by their `sender`) to the sibling's callbacks instead of its
// own. Closing the first client ends the session and the sibling with it.
func (j *JanusClient) AttachSibling(ctx context.Context) (*JanusClient, error) {
	sib := &JanusClient{c: j.c, p: j.p, sessionID: j.SessionID(), retryDelay: j.retryDelay}
	id, err := sib.Attach(ctx)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	if j.siblings == nil {
		j.siblings = map[int64]*JanusClient{}
	}
	j.siblings[id] = sib
	j.mu.Unlock()
	return sib, nil
}

// CreateRoom creates the videoroom of the Space. The gateway refuses with
// code 427 when the room exists already.
func (j *JanusClient) CreateRoom(ctx context.Context, withDummyPublisher bool) error {
	_, err := j.message(ctx, vars{
		"request":               "create",
		"audiocodec":            "opus",
		"videocodec":            "h264",
		"transport_wide_cc_ext": true,
		"app_component":         "audio-room",
		"h264_profile":          "42e01f",
		"dummy_publisher":       withDummyPublisher,
	}, nil)
	return err
}

// DestroyRoom destroys the videoroom.
func (j *JanusClient) DestroyRoom(ctx context.Context) error {
	_, err := j.message(ctx, vars{"request": "destroy"}, nil)
	return err
}

// JoinAsPublisher joins the room as a publisher; display defaults to the
// Periscope user id. The publisher id arrives as an event: see
// OnPublisherID and WaitForEvent.
func (j *JanusClient) JoinAsPublisher(ctx context.Context, display string) error {
	_, err := j.message(ctx, vars{
		"request": "join",
		"ptype":   "publisher",
		"display": firstNonEmpty(display, j.p.PeriscopeUserID),
	}, nil)
	return err
}

// JoinAsSubscriber joins the room as a subscriber of streams. The gateway
// then sends an SDP offer (OnJSEP) that SendSDPAnswer completes.
func (j *JanusClient) JoinAsSubscriber(ctx context.Context, streams []JanusStream) error {
	_, err := j.message(ctx, vars{"request": "join", "ptype": "subscriber", "streams": spacesList(streams)}, nil)
	return err
}

// ListParticipants returns the participants of the room; the ones with a
// true `publisher` are sending audio.
func (j *JanusClient) ListParticipants(ctx context.Context) ([]map[string]any, error) {
	resp, err := j.message(ctx, vars{"request": "listparticipants"}, nil)
	if err != nil {
		return nil, err
	}
	return janusMaps(getSlice(resp, "plugindata", "data", "participants")), nil
}

// Subscribe adds streams to the subscription of the handle.
func (j *JanusClient) Subscribe(ctx context.Context, streams []JanusStream) error {
	_, err := j.message(ctx, vars{"request": "subscribe", "streams": spacesList(streams)}, nil)
	return err
}

// UpdateStreams adds and removes streams of the subscription in one go.
func (j *JanusClient) UpdateStreams(ctx context.Context, subscribe, unsubscribe []JanusStream) error {
	_, err := j.message(ctx, vars{
		"request":     "update",
		"subscribe":   spacesList(subscribe),
		"unsubscribe": spacesList(unsubscribe),
	}, nil)
	return err
}

// SwitchStreams points subscribed streams at other feeds without a new SDP
// exchange.
func (j *JanusClient) SwitchStreams(ctx context.Context, streams []JanusStream) error {
	_, err := j.message(ctx, vars{"request": "switch", "streams": spacesList(streams)}, nil)
	return err
}

// JanusOfferOptions are the optional parameters of SendSDPOffer.
type JanusOfferOptions struct {
	StreamName  string
	SessionUUID string // the chatman session publishing the stream
	VidmanToken string // the JanusParams.Token of the session
	ICERestart  bool
}

// SendSDPOffer publishes: it configures the publisher handle with the SDP
// offer of the local peer connection. The answer arrives through OnJSEP.
func (j *JanusClient) SendSDPOffer(ctx context.Context, sdp string, opts *JanusOfferOptions) error {
	if opts == nil {
		opts = &JanusOfferOptions{}
	}
	// No `descriptions`: the gateway answers 429 ("Error processing SDP")
	// when it is present. The web client has it undefined, which its JSON
	// encoder drops.
	payload := vars{
		"request":      "configure",
		"session_uuid": opts.SessionUUID,
		"stream_name":  opts.StreamName,
		"vidman_token": opts.VidmanToken,
	}
	if opts.ICERestart {
		payload["restart"] = true
	}
	_, err := j.message(ctx, payload, &JanusJSEP{Type: "offer", SDP: sdp})
	return err
}

// SendSDPAnswer answers the SDP offer of the gateway and starts the
// subscription.
func (j *JanusClient) SendSDPAnswer(ctx context.Context, sdp string) error {
	_, err := j.message(ctx, vars{"request": "start"}, &JanusJSEP{Type: "answer", SDP: sdp})
	return err
}

// Unpublish stops publishing without leaving the room.
func (j *JanusClient) Unpublish(ctx context.Context) error {
	_, err := j.message(ctx, vars{"request": "unpublish"}, nil)
	return err
}

// Leave leaves the room.
func (j *JanusClient) Leave(ctx context.Context) error {
	_, err := j.message(ctx, vars{"request": "leave"}, nil)
	return err
}

// Detach releases the plugin handle. Best effort: a failure is not
// reported, the gateway drops the handle with its session anyway.
func (j *JanusClient) Detach(ctx context.Context) {
	if session, handle := j.SessionID(), j.HandleID(); session != 0 && handle != 0 {
		_, _ = j.dispatch(ctx, vars{"janus": "detach"}, fmt.Sprintf("%d/%d", session, handle))
	}
}

// Destroy ends the Janus session, best effort like Detach. The client
// holds no session afterwards.
func (j *JanusClient) Destroy(ctx context.Context) {
	session := j.SessionID()
	if session == 0 {
		return
	}
	_, _ = j.dispatch(ctx, vars{"janus": "destroy"}, fmt.Sprint(session))
	j.mu.Lock()
	j.sessionID = 0
	j.mu.Unlock()
}

// --- long poll ---

// poll runs one long poll of the session. An empty map means the gateway
// had nothing to say.
func (j *JanusClient) poll(ctx context.Context, session int64, timeout time.Duration) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := fmt.Sprintf("%s/%d?maxev=1", j.p.GatewayURL, session)
	resp, err := j.c.send(ctx, http.MethodGet, u, j.header(), nil, false)
	if err != nil {
		return nil, err
	}
	fail := func(format string, args ...any) error {
		e := newErr(ErrSpace, format, args...)
		e.StatusCode, e.Header = resp.StatusCode, resp.Header
		return e
	}
	if resp.StatusCode >= 400 {
		return nil, fail("%s returned HTTP %d: %s", u, resp.StatusCode, truncate(string(resp.Body), 300))
	}
	data, err := decodeJSON(resp.Body)
	if err != nil {
		return nil, fail("%s returned a non-JSON body: %s", u, truncate(string(resp.Body), 300))
	}
	return getMap(data), nil
}

// StartPolling starts the long poll of the session in the background; its
// events go to the callbacks. Videoroom events and the gateway's SDP only
// ever arrive this way, so it must be running before a join or an offer is
// sent. It runs until Close; a second call is a no-op.
func (j *JanusClient) StartPolling() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pollDone != nil {
		select {
		case <-j.pollDone:
		default:
			return
		}
	}
	// The poller outlives the call that started it, hence no caller ctx.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	j.stopPoll, j.pollDone = cancel, done
	go func() {
		defer close(done)
		j.pollLoop(ctx)
	}()
}

func (j *JanusClient) pollLoop(ctx context.Context) {
	for ctx.Err() == nil {
		session := j.SessionID()
		if session == 0 {
			return
		}
		event, err := j.poll(ctx, session, janusPollTimeout)
		if err != nil {
			if spacesSleep(ctx, j.retryDelay) != nil {
				return
			}
			continue
		}
		if len(event) > 0 {
			j.handleEvent(event)
		}
	}
}

// handleEvent hands an event to the callbacks: OnEvent of this client
// first, then the typed callbacks of the client whose handle sent it.
func (j *JanusClient) handleEvent(event map[string]any) {
	if j.OnEvent != nil {
		j.OnEvent(event)
	}
	target := j
	if sender, ok := lookupInt(event, "sender"); ok {
		j.mu.Lock()
		if sib := j.siblings[sender]; sib != nil {
			target = sib
		}
		j.mu.Unlock()
	}
	// An event can carry the outcome of an earlier request, such as the
	// SDP answer to a configure whose HTTP answer was a bare ack.
	if jsep := janusJSEP(event); jsep != nil && target.OnJSEP != nil {
		target.OnJSEP(*jsep, event)
	}
	plugin := getMap(event, "plugindata", "data")
	videoroom := getStr(plugin, "videoroom")
	if videoroom == "joined" && target.OnPublisherID != nil {
		if id, ok := lookupInt(plugin, "id"); ok {
			target.OnPublisherID(id)
		}
	}
	if publishers := getSlice(plugin, "publishers"); len(publishers) > 0 && target.OnPublishers != nil {
		target.OnPublishers(janusMaps(publishers))
	}
	if (videoroom == "attached" || videoroom == "updated") && target.OnAttached != nil {
		if streams := getSlice(plugin, "streams"); len(streams) > 0 {
			target.OnAttached(janusMaps(streams))
		}
	}
}

func janusMaps(list []any) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		if m := getMap(list, i); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// WaitForEvent long-polls the session once, hands the event to the
// callbacks and returns it; nil when nothing arrived within timeout. It is
// the alternative to StartPolling for a short exchange and must not be
// used while that poller runs.
func (j *JanusClient) WaitForEvent(ctx context.Context, timeout time.Duration) (map[string]any, error) {
	session := j.SessionID()
	if session == 0 {
		return nil, newErr(ErrSpace, "the Janus session is not created")
	}
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil, nil
		}
		event, err := j.poll(ctx, session, min(janusPollTimeout, left+time.Second))
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return nil, nil // the poll ran out of time, not the caller
			}
			return nil, err
		}
		if len(event) > 0 {
			j.handleEvent(event)
			return event, nil
		}
	}
}

// Close stops the poller, releases the handle and ends the session, all
// best effort. ctx bounds the two requests; pass one that is still alive.
func (j *JanusClient) Close(ctx context.Context) {
	j.mu.Lock()
	stop, done := j.stopPoll, j.pollDone
	j.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
	j.Detach(ctx)
	j.Destroy(ctx)
}

// ListPublishers returns the participants of the room that are sending
// audio, as the streams JoinAsSubscriber takes (mid "0"): what a listener
// subscribes to when it was told no streams.
func (j *JanusClient) ListPublishers(ctx context.Context) ([]JanusStream, error) {
	participants, err := j.ListParticipants(ctx)
	if err != nil {
		return nil, err
	}
	var out []JanusStream
	for _, p := range participants {
		if id, ok := lookupInt(p, "id"); ok && getBool(p, "publisher") {
			out = append(out, JanusStream{Feed: id, Mid: "0"})
		}
	}
	return out, nil
}

// --- host sessions ---

type hostSessionKey struct {
	s  *Spaces
	id string
}

// hostSessions remembers the chatman session of the host of each Space it
// opened voice for. The Spaces struct is declared with the HTTP half of
// the facade and has no field for it.
var hostSessions sync.Map

// SetHostSession records the chatman session of the host of a Space. The
// voice package does it when it opens the host's session; RemoveAdmin-like
// calls that need the host's session read it back with HostSession.
func (s *Spaces) SetHostSession(spaceID, sessionUUID string) {
	hostSessions.Store(hostSessionKey{s, spacesExtractID(spaceID)}, sessionUUID)
}

// HostSession returns the chatman session of the host of a Space as
// recorded by SetHostSession, "" when unknown.
func (s *Spaces) HostSession(spaceID string) string {
	v, _ := hostSessions.Load(hostSessionKey{s, spacesExtractID(spaceID)})
	uuid, _ := v.(string)
	return uuid
}

// --- going live ---

// goLiveTimeout is how long GoLive waits for the room to answer the join of
// the publisher.
var goLiveTimeout = 15 * time.Second

// GoLive takes a Space created by CreateSpace live: it opens a Janus
// session, creates the room of the broadcast, joins it as the publisher
// (proxsee answers publishBroadcast with 500 until there is one), publishes
// the broadcast with those ids and registers the host as admin, then tears
// the session down again. The Space stays live; the host's audio comes
// later through a WebRTC publisher (the voice package).
//
// Only p.Title, p.Topics, p.ConversationControls and p.Extra are read; the
// Janus identifiers are filled in here. A Space without publisher is ended
// again, so no zombie broadcast is left behind. Do not call it for a
// scheduled Space: that has no gateway yet.
func (s *Spaces) GoLive(ctx context.Context, created *CreatedSpace, p PublishSpaceParams) error {
	if created == nil || created.BroadcastID == "" {
		return fmt.Errorf("twitg0: the created space has no broadcast id")
	}
	if created.WebRTCGatewayURL == "" {
		return newErr(ErrSpace, "the created space has no webrtc_gw_url (a scheduled Space cannot go live)")
	}
	j := s.NewJanus(JanusParams{
		GatewayURL:      created.WebRTCGatewayURL,
		Token:           created.Credential,
		PeriscopeUserID: s.Proxsee.PeriscopeUserID(),
		RoomID:          created.BroadcastID,
	})
	// The session is torn down whatever happens, and with a ctx that
	// outlives a cancelled caller.
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), janusTimeout)
		defer cancel()
		j.Close(cctx)
	}()
	if _, err := j.Create(ctx); err != nil {
		return err
	}
	if _, err := j.Attach(ctx); err != nil {
		return err
	}
	if err := j.CreateRoom(ctx, false); err != nil {
		return err
	}
	if err := j.JoinAsPublisher(ctx, ""); err != nil {
		return err
	}

	// The publisher id comes with the `joined` event of the long poll.
	var publisher int64
	deadline := time.Now().Add(goLiveTimeout)
	for publisher == 0 && time.Now().Before(deadline) {
		event, err := j.WaitForEvent(ctx, min(10*time.Second, time.Until(deadline)))
		if err != nil {
			return err
		}
		if event == nil {
			break
		}
		if plugin := getMap(event, "plugindata", "data"); getStr(plugin, "videoroom") == "joined" {
			if id, ok := lookupInt(plugin, "id"); ok {
				publisher = id
			}
			break
		}
	}
	if publisher == 0 {
		if _, err := s.Proxsee.EndBroadcast(ctx, created.BroadcastID); err != nil && !errors.Is(err, ErrSpace) {
			return err
		}
		return newErr(ErrSpace, "could not obtain the Janus publisher id; space creation aborted")
	}
	p.JanusPublisherID = publisher
	p.WebRTCSessionID = j.SessionID()
	p.WebRTCHandleID = j.HandleID()
	return s.PublishSpace(ctx, created, p)
}

// CreateLiveSpace is CreateSpace followed by GoLive: the equivalent of
// twifork's create_space(auto_publish=True). A scheduled Space (opts with a
// ScheduledStart) is not taken live. publishExtra is laid over the
// publishBroadcast payload, which is where the web client puts the title
// (as `status`; GoLive sends title already).
//
// When going live fails the created Space is returned together with the
// error, so the caller can end it with EndSpace.
func (s *Spaces) CreateLiveSpace(ctx context.Context, title string, controls SpaceConversationControls, opts *CreateSpaceOptions, publishExtra map[string]any) (*CreatedSpace, error) {
	created, err := s.CreateSpace(ctx, title, controls, opts)
	if err != nil {
		return nil, err
	}
	if opts != nil && !opts.ScheduledStart.IsZero() {
		return created, nil
	}
	p := PublishSpaceParams{Title: title, ConversationControls: controls, Extra: publishExtra}
	if opts != nil {
		p.Topics = opts.Topics
	}
	if err := s.GoLive(ctx, created, p); err != nil {
		return created, err
	}
	return created, nil
}
