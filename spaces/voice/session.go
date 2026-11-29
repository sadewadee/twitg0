package voice

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/spaces"
)

// Timeouts of Connect, as the web client uses them.
var (
	publisherIDTimeout = 15 * time.Second
	negotiateTimeout   = 25 * time.Second
	trackSettle        = 200 * time.Millisecond
)

// SessionOptions describe a voice session.
type SessionOptions struct {
	JanusURL        string
	VidManToken     string
	StreamName      string
	SessionUUID     string
	Display         string
	PeriscopeUserID string
	RoomID          string
	// OnAudioTrack receives the remote audio while listening.
	OnAudioTrack func(*webrtc.TrackRemote)
}

// ConnectOptions are the parameters of Session.Connect.
type ConnectOptions struct {
	// ICEServers are the STUN / TURN servers; none means direct
	// connections only.
	ICEServers []webrtc.ICEServer
	// AsPublisher publishes AudioTrack; otherwise the session subscribes
	// to Streams, or to every publisher in the room when there are none.
	AsPublisher bool
	// CreateRoom creates the Janus room first (the host); a room that
	// already exists is fine.
	CreateRoom         bool
	WithDummyPublisher bool
	Streams            []any
	// AudioTrack is what a publisher sends: Opus at 48 kHz, e.g. a
	// webrtc.TrackLocalStaticSample fed with Opus frames.
	AudioTrack webrtc.TrackLocal
	// SettingEngine tunes the peer connection, ICE gathering above all:
	// which interfaces and network types offer candidates. Nil means
	// DefaultSettingEngine.
	SettingEngine *webrtc.SettingEngine
}

// virtualInterfaces are name prefixes of the bridges and veth pairs that
// container and VM hosts create by the hundred. Their addresses never
// reach X's gateway, yet every one of them adds candidates whose
// connectivity checks crowd out the real path until negotiation times out.
var virtualInterfaces = []string{
	"docker", "br-", "veth", "virbr", "vnet", "vmnet", "vboxnet", "lxc", "lxdbr", "podman",
	"cni", "flannel", "cali", "weave", "kube-", "cilium", "vxlan", "genev", "tap",
}

// DefaultInterfaceFilter keeps an interface for ICE unless its name marks
// it as a container or VM bridge (docker0, br-*, veth*, virbr*, cni*...).
func DefaultInterfaceFilter(name string) bool {
	for _, p := range virtualInterfaces {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	return true
}

// DefaultSettingEngine gathers IPv4 UDP candidates on the interfaces
// DefaultInterfaceFilter keeps. Start from it to narrow gathering further
// on an unusual host, e.g. with SetInterfaceFilter or SetIPFilter.
func DefaultSettingEngine() *webrtc.SettingEngine {
	se := &webrtc.SettingEngine{}
	se.SetInterfaceFilter(DefaultInterfaceFilter)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	return se
}

// Session is a WebRTC voice session in a Space: speaking (publishing an
// audio track) or listening (receiving the room's audio).
type Session struct {
	SessionOptions
	Janus *JanusClient
	// PC is the peer connection, once Connect made it.
	PC *webrtc.PeerConnection
	// PublisherID is the Janus publisher id of a speaking session.
	PublisherID int64
	// RemoteAudio is the received audio of a listening session.
	RemoteAudio *webrtc.TrackRemote

	subscriber *JanusClient // the host's second handle, see Connect

	mu          sync.Mutex
	publisherCh chan int64
	streams     []any
	seenJSEP    map[string]bool
	jsepWG      sync.WaitGroup
	candidates  int // local ICE candidates gathered, for the timeout error
	connected   chan struct{}
	failed      chan struct{}
	negErr      error
	closeCtx    context.Context
	cancel      context.CancelFunc
}

// NewSession returns a voice session; c's transport carries the Janus
// requests.
func NewSession(c *twitg0.Client, o SessionOptions) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		SessionOptions: o,
		Janus:          NewJanusClient(c, o.JanusURL, o.VidManToken, o.PeriscopeUserID, o.RoomID),
		publisherCh:    make(chan int64, 1),
		seenJSEP:       map[string]bool{},
		connected:      make(chan struct{}),
		failed:         make(chan struct{}),
		closeCtx:       ctx,
		cancel:         cancel,
	}
}

func newPeerConnection(servers []webrtc.ICEServer, se *webrtc.SettingEngine) (*webrtc.PeerConnection, error) {
	if se == nil {
		se = DefaultSettingEngine()
	}
	return webrtc.NewAPI(webrtc.WithSettingEngine(*se)).NewPeerConnection(webrtc.Configuration{ICEServers: servers})
}

// Connect opens the Janus session and negotiates the peer connection. It
// returns once the connection (DTLS included) is up, and closes the
// session when negotiation fails or times out.
func (s *Session) Connect(ctx context.Context, o ConnectOptions) error {
	j := s.Janus
	j.OnPublisherID = s.resolvePublisher
	j.OnPublishers = func(p []any) { s.mu.Lock(); s.streams = p; s.mu.Unlock() }
	j.OnJSEP = s.onJSEP

	if _, err := j.Create(ctx); err != nil {
		return err
	}
	if _, err := j.Attach(ctx); err != nil {
		return err
	}

	// A host also attaches a second handle on the same session and
	// subscribes to its own feed; without it X marks the Space timed out
	// after about two minutes, media flowing or not. Only the main handle
	// polls (a second poller would steal events); it routes the second
	// handle's events by sender.
	if o.AsPublisher {
		j2 := NewJanusClient(j.c, j.JanusURL, j.VidManToken, s.PeriscopeUserID, s.RoomID)
		j2.SessionID = j.SessionID
		if _, err := j2.Attach(ctx); err != nil {
			return err
		}
		s.subscriber = j2
		j.OnRawEvent = func(evt map[string]any) {
			if sender, ok := jsonx.LookupInt(evt, "sender"); !ok || sender != j2.HandlerID {
				return
			}
			if jsep := jsonx.Map(evt, "jsep"); len(jsep) > 0 && j2.OnJSEP != nil {
				j2.OnJSEP(jsep, evt)
			}
			if jsonx.Str(evt, "plugindata", "data", "videoroom") == "attached" && j2.OnAttached != nil {
				j2.OnAttached(jsonx.Slice(evt, "plugindata", "data", "streams"))
			}
		}
	}

	pc, err := newPeerConnection(o.ICEServers, o.SettingEngine)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.PC = pc
	s.mu.Unlock()
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		s.mu.Lock()
		s.RemoteAudio = track
		s.mu.Unlock()
		if s.OnAudioTrack != nil {
			s.OnAudioTrack(track)
		}
	})
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			s.mu.Lock()
			s.candidates++
			s.mu.Unlock()
		}
	})
	var once sync.Once
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			once.Do(func() { close(s.connected) })
		}
	})
	// Janus sends videoroom events and SDP only through the long poll,
	// which has to run before join and configure.
	j.StartPolling()

	if o.AsPublisher {
		if err := s.publish(ctx, o); err != nil {
			return err
		}
	} else if err := s.subscribe(ctx, o); err != nil {
		return err
	}

	// ICE alone is not enough: DTLS can stay stuck connecting, giving a
	// track that never carries a frame. Wait for the whole connection.
	timer := time.NewTimer(negotiateTimeout)
	defer timer.Stop()
	select {
	case <-s.connected:
		return nil
	case <-s.failed:
		s.mu.Lock()
		negErr := s.negErr
		s.mu.Unlock()
		s.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("%w: WebRTC SDP negotiation failed: %w", spaces.ErrSpace, negErr)
	case <-timer.C:
		role := "listener"
		if o.AsPublisher {
			role = "publisher"
		}
		s.mu.Lock()
		n := s.candidates
		s.mu.Unlock()
		ice := pc.ICEConnectionState()
		s.Close(context.WithoutCancel(ctx))
		return fmt.Errorf("%w: %s WebRTC/DTLS negotiation timed out (%d local ICE candidates gathered, ICE state %s; "+
			"on a host with many interfaces narrow gathering with ConnectOptions.SettingEngine)", spaces.ErrSpace, role, n, ice)
	case <-ctx.Done():
		s.Close(context.WithoutCancel(ctx))
		return ctx.Err()
	}
}

func (s *Session) publish(ctx context.Context, o ConnectOptions) error {
	j := s.Janus
	if o.CreateRoom {
		if err := j.CreateRoom(ctx, o.WithDummyPublisher); err != nil {
			// The room exists when the host joins their own Space again.
			msg := err.Error()
			if !containsFold(msg, "already exists") && !containsFold(msg, "427") {
				return err
			}
		}
	}
	if err := j.JoinAsPublisher(ctx, s.Display); err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, publisherIDTimeout)
	publisherID, err := s.WaitForPublisherID(wctx)
	cancel()
	if err == nil && s.subscriber != nil {
		// Subscribing to our own feed on the second handle keeps the Space
		// from being timed out.
		_ = s.subscriber.JoinAsSubscriber(ctx, []any{map[string]any{"feed": publisherID, "mid": "0"}})
	}
	if o.AudioTrack != nil {
		// sendonly, as the web client does: sendrecv makes X's SFU take
		// the session for a listener and drop it after about a minute.
		if _, err := s.PC.AddTransceiverFromTrack(o.AudioTrack, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
			return err
		}
	}
	// Give the track time to be ready before the offer.
	select {
	case <-time.After(trackSettle):
	case <-ctx.Done():
		return ctx.Err()
	}
	offer, err := s.PC.CreateOffer(nil)
	if err != nil {
		return err
	}
	sdp, err := s.setLocal(offer)
	if err != nil {
		return err
	}
	return j.SendSDPOffer(ctx, sdp, s.StreamName, s.SessionUUID, j.VidManToken, false)
}

func (s *Session) subscribe(ctx context.Context, o ConnectOptions) error {
	if _, err := s.PC.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return err
	}
	streams := NormalizeAudioStreams(o.Streams)
	if len(streams) == 0 {
		participants, err := s.Janus.ListParticipants(ctx)
		if err != nil {
			return err
		}
		for _, p := range participants {
			if jsonx.Bool(p, "publisher") && jsonx.Has(p, "id") {
				streams = append(streams, map[string]any{"feed": jsonx.Dig(p, "id"), "mid": "0"})
			}
		}
	}
	if len(streams) == 0 {
		return fmt.Errorf("%w: no active audio publisher in the Space", spaces.ErrSpace)
	}
	// The gateway answers the join with an SDP offer through the long
	// poll; onJSEP answers it and so completes the `start` request.
	return s.Janus.JoinAsSubscriber(ctx, streams)
}

// setLocal sets a local description and waits for ICE gathering: the
// gateway takes the whole SDP at once, no trickled candidates.
func (s *Session) setLocal(desc webrtc.SessionDescription) (string, error) {
	gathered := webrtc.GatheringCompletePromise(s.PC)
	if err := s.PC.SetLocalDescription(desc); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-s.closeCtx.Done():
		return "", s.closeCtx.Err()
	}
	return s.PC.LocalDescription().SDP, nil
}

func (s *Session) resolvePublisher(id int64) {
	s.mu.Lock()
	s.PublisherID = id
	s.mu.Unlock()
	select {
	case s.publisherCh <- id:
	default:
	}
}

// WaitForPublisherID waits until the gateway reports the publisher id.
func (s *Session) WaitForPublisherID(ctx context.Context) (int64, error) {
	s.mu.Lock()
	id := s.PublisherID
	s.mu.Unlock()
	if id != 0 {
		return id, nil
	}
	select {
	case id := <-s.publisherCh:
		return id, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Streams are the room's publishers as last reported by the gateway.
func (s *Session) Streams() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams
}

func (s *Session) onJSEP(jsep, _ map[string]any) {
	s.mu.Lock()
	ready := s.PC != nil
	s.mu.Unlock()
	if !ready {
		return
	}
	s.jsepWG.Add(1)
	go func() {
		defer s.jsepWG.Done()
		if err := s.applyRemoteJSEP(jsep); err != nil && s.closeCtx.Err() == nil {
			s.mu.Lock()
			first := s.negErr == nil
			if first {
				s.negErr = err
			}
			s.mu.Unlock()
			if first {
				close(s.failed)
			}
		}
	}()
}

func (s *Session) applyRemoteJSEP(jsep map[string]any) error {
	sdp := jsonx.Str(jsep, "sdp")
	if sdp == "" {
		return nil
	}
	typ := jsonx.FirstNonEmpty(jsonx.Str(jsep, "type"), "answer")
	key := typ + "\x00" + sdp
	s.mu.Lock()
	seen := s.seenJSEP[key]
	s.seenJSEP[key] = true
	pc := s.PC
	s.mu.Unlock()
	if seen || pc == nil {
		return nil
	}
	var t webrtc.SDPType
	if err := t.UnmarshalJSON([]byte(`"` + typ + `"`)); err != nil {
		return err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: t, SDP: sdp}); err != nil {
		return err
	}
	if t != webrtc.SDPTypeOffer {
		return nil
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	local, err := s.setLocal(answer)
	if err != nil {
		return err
	}
	_, err = s.Janus.SendSDPAnswer(s.closeCtx, local)
	return err
}

// Close closes the peer connection and the Janus session.
func (s *Session) Close(ctx context.Context) error {
	s.cancel()
	s.jsepWG.Wait()
	var err error
	s.mu.Lock()
	pc := s.PC
	s.PC = nil
	s.mu.Unlock()
	if pc != nil {
		err = pc.Close()
	}
	s.Janus.Close(ctx)
	return err
}

// NormalizeAudioStreams turns API or Janus stream records into the
// subscriber join shape [{feed, mid}].
func NormalizeAudioStreams(streams []any) []any {
	out := []any{}
	for _, st := range streams {
		feed := firstPresent(st, "feed", "feed_id", "id")
		if feed == nil {
			continue
		}
		mid := "0"
		if v := firstPresent(st, "mid", "feed_mid"); v != nil {
			if m := fmt.Sprint(v); m != "" {
				mid = m
			}
		}
		out = append(out, map[string]any{"feed": feed, "mid": mid})
	}
	return out
}

// firstPresent is Python's `a or b or c` over the keys of a record.
func firstPresent(v any, keys ...string) any {
	for _, k := range keys {
		x := jsonx.Dig(v, k)
		if x == nil || x == "" || x == false {
			continue
		}
		if n, ok := x.(interface{ String() string }); ok && n.String() == "0" {
			continue
		}
		return x
	}
	return nil
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
