package voice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sadewadee/twitg0"
)

const (
	// publisherIDTimeout is how long Connect waits for the room to report
	// the id of a new publisher before it goes on without.
	publisherIDTimeout = 15 * time.Second
	// negotiationTimeout bounds the wait for the peer connection to come
	// up, DTLS included.
	negotiationTimeout = 25 * time.Second
	// gatherTimeout bounds ICE candidate gathering before an SDP goes out.
	gatherTimeout = 10 * time.Second
)

// Mode is the direction of a Session.
type Mode int

const (
	// ModePublish sends audio: the host or an approved speaker.
	ModePublish Mode = iota
	// ModeListen receives the audio of the room's publishers.
	ModeListen
)

// SessionParams addresses a Space's Janus room and tunes its Session.
type SessionParams struct {
	// GatewayURL and Token come from ChatmanAPI.NegotiateStream
	// (webrtc_gw_url, janus_jwt) or from CreatedSpace.
	GatewayURL string
	Token      string
	// StreamName and SessionUUID are sent along with the SDP offer of a
	// publisher; SessionUUID is the chatman session.
	StreamName  string
	SessionUUID string
	// Display is the publisher's display name; "" means the Periscope user id.
	Display         string
	PeriscopeUserID string
	// RoomID is the id of the Space.
	RoomID string

	// OnTrack is called for every audio track the room sends, as soon as
	// its first packet has arrived. The track must be read (ReadRTP) from
	// a goroutine of its own, or its packets pile up unused: this is where
	// to hand it to a decoder or to write the Opus stream to a file.
	OnTrack func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver)
	// API builds the peer connection; nil means pion's defaults, which
	// carry the Opus codec a Space needs. Pass one to change ICE settings
	// or the interceptors.
	API *webrtc.API
}

// ConnectOptions are the parameters of Session.Connect.
type ConnectOptions struct {
	// Mode is ModePublish (the zero value) or ModeListen.
	Mode Mode
	// ICEServers are STUN/TURN servers. None by default: X's TURN server
	// (turns:turn.pscp.tv:443) drops the TLS connection after about a
	// minute, which kills the media path and makes the SFU drop the
	// publisher, so the connection is direct (host candidates only) unless
	// asked otherwise. ProxseeAPI.GetTurnServers lists X's.
	ICEServers []webrtc.ICEServer

	// Track is the audio a publisher sends, required for ModePublish. Pion
	// paces its own senders by the timestamps of what is written to the
	// track, so unlike aiortc's tracks it needs no sleeping to play in
	// real time, as long as the source is written at real-time speed.
	Track webrtc.TrackLocal
	// CreateRoom creates the Janus room before joining (a host does). A
	// room that exists already is fine.
	CreateRoom         bool
	WithDummyPublisher bool

	// Streams are the publishers a listener subscribes to, see
	// twitg0.JanusAudioStreams. When empty, the room is asked who is
	// sending audio.
	Streams []twitg0.JanusStream
}

// Session is a WebRTC session on a Space's Janus videoroom: the peer
// connection, and the signalling around it that a twitg0.JanusClient
// carries. Get one from Speak, Host or Listen, or build it by hand with
// NewSession and Connect.
//
// Keep a Session open as long as the Space should stay connected, and
// Close it. One account can hold several Sessions, even in different
// Spaces, at once.
type Session struct {
	p      SessionParams
	janus  *twitg0.JanusClient
	sub    *twitg0.JanusClient // second handle of a publisher, see Connect
	pc     *webrtc.PeerConnection
	mode   Mode
	runCtx context.Context
	stop   context.CancelFunc

	mu          sync.Mutex
	closed      bool
	publisherID int64
	pubReady    chan struct{} // closed when publisherID is set
	seen        map[[2]string]bool
	remote      *webrtc.TrackRemote
	failErr     error
	wg          sync.WaitGroup
	connected   chan struct{}
	failed      chan struct{}
	failOnce    sync.Once
	connOnce    sync.Once
}

// NewSession returns a Session for a room of a Space's Janus gateway.
// Nothing is sent until Connect.
func NewSession(s *twitg0.Spaces, p SessionParams) *Session {
	runCtx, stop := context.WithCancel(context.Background())
	return &Session{
		p: p,
		janus: s.NewJanus(twitg0.JanusParams{
			GatewayURL:      p.GatewayURL,
			Token:           p.Token,
			PeriscopeUserID: p.PeriscopeUserID,
			RoomID:          p.RoomID,
		}),
		runCtx:    runCtx,
		stop:      stop,
		pubReady:  make(chan struct{}),
		seen:      map[[2]string]bool{},
		connected: make(chan struct{}),
		failed:    make(chan struct{}),
	}
}

// Janus returns the signalling client of the session, for the room
// requests the Session does not wrap.
func (s *Session) Janus() *twitg0.JanusClient { return s.janus }

// PeerConnection returns the peer connection, nil before Connect.
func (s *Session) PeerConnection() *webrtc.PeerConnection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pc
}

// PublisherID is the id the room gave the publisher, 0 for a listener or
// while it is not known.
func (s *Session) PublisherID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publisherID
}

// SessionUUID is the chatman session of the voice session.
func (s *Session) SessionUUID() string { return s.p.SessionUUID }

// RoomID is the id of the Janus room, the Space's id.
func (s *Session) RoomID() string { return s.p.RoomID }

// RemoteTrack returns the first audio track received, nil until there is
// one. Listen it with SessionParams.OnTrack instead of polling for it.
func (s *Session) RemoteTrack() *webrtc.TrackRemote {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remote
}

// Done is closed when the session has failed after Connect: the peer
// connection went to the failed or closed state.
func (s *Session) Done() <-chan struct{} { return s.failed }

func (s *Session) fail(err error) {
	s.failOnce.Do(func() {
		s.mu.Lock()
		s.failErr = err
		s.mu.Unlock()
		close(s.failed)
	})
}

func (s *Session) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failErr
}

func spaceError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", twitg0.ErrSpace, fmt.Sprintf(format, args...))
}

// Connect opens the Janus session, negotiates the media and returns once
// the peer connection, DTLS included, is up. On any failure the session is
// closed again.
//
// A publisher also attaches a second videoroom handle to the Janus session
// and subscribes it to its own feed, as the web client does (its `t8`
// handle). Without it the backend marks the Space TimedOut after about two
// minutes while audio is still flowing. Only the main handle long-polls the
// session, since a second poller steals events (the SDP answer gets lost);
// the poller hands events of the second handle to it by their sender.
func (s *Session) Connect(ctx context.Context, opts ConnectOptions) (err error) {
	if opts.Mode == ModePublish && opts.Track == nil {
		return fmt.Errorf("twitg0/voice: publishing needs an audio track")
	}
	s.mu.Lock()
	if s.pc != nil || s.closed {
		s.mu.Unlock()
		return fmt.Errorf("twitg0/voice: Connect on a session that is connected or closed")
	}
	s.mode = opts.Mode
	cfg := webrtc.Configuration{ICEServers: opts.ICEServers}
	var pc *webrtc.PeerConnection
	if s.p.API != nil {
		pc, err = s.p.API.NewPeerConnection(cfg)
	} else {
		pc, err = webrtc.NewPeerConnection(cfg)
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.pc = pc
	s.mu.Unlock()

	defer func() {
		if err != nil {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = s.Close(cctx)
		}
	}()

	pc.OnTrack(s.onTrack)
	pc.OnConnectionStateChange(s.onConnectionState)
	s.janus.OnPublisherID = s.resolvePublisher
	s.janus.OnJSEP = s.onJSEP

	if _, err = s.janus.Create(ctx); err != nil {
		return err
	}
	if _, err = s.janus.Attach(ctx); err != nil {
		return err
	}
	if opts.Mode == ModePublish {
		if s.sub, err = s.janus.AttachSibling(ctx); err != nil {
			return err
		}
	}
	// Janus delivers videoroom events and the SDP through the long poll
	// alone, so it runs before the first join or offer.
	s.janus.StartPolling()

	if opts.Mode == ModePublish {
		err = s.publish(ctx, opts)
	} else {
		err = s.subscribe(ctx, opts)
	}
	if err != nil {
		return err
	}
	return s.awaitConnected(ctx)
}

func (s *Session) publish(ctx context.Context, opts ConnectOptions) error {
	if opts.CreateRoom {
		if err := s.janus.CreateRoom(ctx, opts.WithDummyPublisher); err != nil && !roomExists(err) {
			// The room exists already when the host rejoins its own
			// Space; that is fine.
			return err
		}
	}
	if err := s.janus.JoinAsPublisher(ctx, s.p.Display); err != nil {
		return err
	}
	// A room that does not report the id in time is not fatal: the offer
	// goes out anyway, only the self-subscription is skipped.
	select {
	case <-s.pubReady:
	case <-time.After(publisherIDTimeout):
	case <-ctx.Done():
		return ctx.Err()
	}
	if id := s.PublisherID(); id != 0 {
		err := s.sub.JoinAsSubscriber(ctx, []twitg0.JanusStream{{Feed: id, Mid: "0"}})
		if err != nil && !errors.Is(err, twitg0.ErrSpace) {
			return err
		}
	}
	// The web client adds its track with an explicit sendonly direction.
	// A sendrecv transceiver makes X's SFU classify the session as a
	// listener and tear it down after about a minute.
	if _, err := s.pc.AddTransceiverFromTrack(opts.Track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
		return err
	}
	offer, err := s.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	sdp, err := s.setLocal(ctx, offer)
	if err != nil {
		return err
	}
	// The answer arrives as an event of the long poll: see onJSEP.
	return s.janus.SendSDPOffer(ctx, sdp, &twitg0.JanusOfferOptions{
		StreamName:  s.p.StreamName,
		SessionUUID: s.p.SessionUUID,
		VidmanToken: s.p.Token,
	})
}

func roomExists(err error) bool {
	var apiErr *twitg0.APIError
	if errors.As(err, &apiErr) && apiErr.Code == 427 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "427")
}

func (s *Session) subscribe(ctx context.Context, opts ConnectOptions) error {
	if _, err := s.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return err
	}
	var streams []twitg0.JanusStream
	for _, st := range opts.Streams {
		if st.Feed != 0 {
			streams = append(streams, st)
		}
	}
	if len(streams) == 0 {
		var err error
		if streams, err = s.janus.ListPublishers(ctx); err != nil {
			return err
		}
	}
	if len(streams) == 0 {
		return spaceError("no active audio publisher in the Space")
	}
	// The negotiation is driven by the server: the join makes Janus send
	// an SDP offer through the long poll, which onJSEP answers.
	return s.janus.JoinAsSubscriber(ctx, streams)
}

// setLocal sets the local description and returns its SDP once ICE
// gathering is complete: Janus gets the candidates inside the SDP, there is
// no trickle.
func (s *Session) setLocal(ctx context.Context, desc webrtc.SessionDescription) (string, error) {
	gathered := webrtc.GatheringCompletePromise(s.pc)
	if err := s.pc.SetLocalDescription(desc); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(gatherTimeout):
		// Go with the candidates found so far.
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return s.pc.LocalDescription().SDP, nil
}

func (s *Session) awaitConnected(ctx context.Context) error {
	role := "publisher"
	if s.mode == ModeListen {
		role = "listener"
	}
	// ICE alone is not enough: DTLS may stay in `connecting`, giving a
	// track and no media.
	timer := time.NewTimer(negotiationTimeout)
	defer timer.Stop()
	select {
	case <-s.connected:
		return nil
	case <-s.failed:
		return spaceError("WebRTC SDP negotiation failed: %v", s.failure())
	case <-timer.C:
		return spaceError("%s WebRTC/DTLS negotiation timed out", role)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) resolvePublisher(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.publisherID == 0 {
		s.publisherID = id
		close(s.pubReady)
	} else {
		s.publisherID = id
	}
}

func (s *Session) onTrack(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
	s.mu.Lock()
	if s.remote == nil {
		s.remote = track
	}
	s.mu.Unlock()
	if s.p.OnTrack != nil {
		s.p.OnTrack(track, receiver)
	}
}

func (s *Session) onConnectionState(state webrtc.PeerConnectionState) {
	switch state {
	case webrtc.PeerConnectionStateConnected:
		s.connOnce.Do(func() { close(s.connected) })
	case webrtc.PeerConnectionStateFailed:
		s.fail(errors.New("the peer connection failed"))
	}
}

// onJSEP applies a session description of the gateway. The same SDP can
// arrive twice, as the HTTP answer of a request and as a long-poll event;
// it is applied once. It runs on the long-poll goroutine, so the work,
// which includes a request, goes to a goroutine of its own.
func (s *Session) onJSEP(jsep twitg0.JanusJSEP, _ map[string]any) {
	if jsep.SDP == "" {
		return
	}
	typ := jsep.Type
	if typ == "" {
		typ = "answer"
	}
	key := [2]string{typ, jsep.SDP}
	s.mu.Lock()
	if s.closed || s.pc == nil || s.seen[key] {
		s.mu.Unlock()
		return
	}
	s.seen[key] = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		if err := s.applyRemote(s.runCtx, typ, jsep.SDP); err != nil && s.runCtx.Err() == nil {
			s.fail(err)
		}
	}()
}

func (s *Session) applyRemote(ctx context.Context, typ, sdp string) error {
	kind := webrtc.SDPTypeAnswer
	if typ == "offer" {
		kind = webrtc.SDPTypeOffer
	}
	if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{Type: kind, SDP: sdp}); err != nil {
		return err
	}
	if kind != webrtc.SDPTypeOffer {
		return nil
	}
	answer, err := s.pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	local, err := s.setLocal(ctx, answer)
	if err != nil {
		return err
	}
	return s.janus.SendSDPAnswer(ctx, local)
}

// Close ends the session: it stops the SDP work in flight, closes the peer
// connection, and leaves Janus (best effort; ctx bounds those requests, so
// pass one that is still alive). It is safe to call more than once.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	pc := s.pc
	s.mu.Unlock()

	s.stop()
	s.wg.Wait()
	var err error
	if pc != nil {
		err = pc.Close()
	}
	s.janus.Close(ctx)
	return err
}
