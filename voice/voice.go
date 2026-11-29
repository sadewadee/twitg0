package voice

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sadewadee/twitg0"
)

// swallow drops a refusal from X (an ErrSpace) and keeps every other
// failure, such as a cancelled context. It marks the calls that are best
// effort.
func swallow(err error) error {
	if errors.Is(err, twitg0.ErrSpace) {
		return nil
	}
	return err
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// janusInfo reads the gateway address and token out of a negotiateStream
// answer; X has sent both snake_case and camelCase names.
func janusInfo(neg map[string]any) (gateway, token string) {
	return str(neg, "webrtc_gw_url", "webrtcGwUrl"), str(neg, "janus_jwt", "janusJwt")
}

// SpeakOptions are the optional parameters of Speak.
type SpeakOptions struct {
	// ICEServers: none by default, see ConnectOptions.ICEServers.
	ICEServers []webrtc.ICEServer
	// SessionUUID reuses an existing chatman session instead of joining
	// again, e.g. after the host approved a speaker request
	// (Spaces.RequestToSpeak, Spaces.WaitForSpeaker): joining a second time
	// is not needed and may be refused. Chatman must already carry the
	// Space's chat token then, which RequestToSpeak leaves it with.
	SessionUUID string
	// JoinAsAdmin and NoAutoJoin shape the join (Spaces.Join) made when
	// no SessionUUID is given; auto join is on by default.
	JoinAsAdmin bool
	NoAutoJoin  bool
	// TrackFunc supplies the track when the track argument is nil. It
	// gets the session before Connect, for a source that needs it.
	TrackFunc func(*Session) webrtc.TrackLocal
	// OnTrack, see SessionParams. A speaker also hears the room.
	OnTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)
	// API, see SessionParams.
	API *webrtc.API
}

// Speak joins a Space as a speaker and opens the WebRTC publish session
// that sends track into it. Returns once the media connection is up.
//
// The account must be allowed to speak: a Space open to everyone, an
// approved request, or a host (use Host for the creator).
//
// After the offer, as the web client does, the speaker is unmuted (X
// starts speakers muted, and the backend then treats the publisher as
// muted) and the published stream is announced (audiospace/stream/publish).
// Both are best effort.
//
// Where twifork takes an aiortc track (file or device through ffmpeg), this
// takes any pion webrtc.TrackLocal, see the package example for an Ogg/Opus
// file. track may be nil if opts.TrackFunc is set.
func Speak(ctx context.Context, s *twitg0.Spaces, space *twitg0.Space, track webrtc.TrackLocal, opts *SpeakOptions) (*Session, error) {
	if opts == nil {
		opts = &SpeakOptions{}
	}
	if space == nil {
		return nil, fmt.Errorf("twitg0/voice: nil space")
	}
	// Checked before joining, which would leave a session behind.
	if track == nil && opts.TrackFunc == nil {
		return nil, fmt.Errorf("twitg0/voice: Speak needs a track or SpeakOptions.TrackFunc")
	}
	uuid := opts.SessionUUID
	if uuid == "" {
		joined, err := s.Join(ctx, space, opts.JoinAsAdmin, !opts.NoAutoJoin)
		if err != nil {
			return nil, err
		}
		uuid = str(joined, "session_uuid")
	}
	if uuid == "" {
		return nil, spaceError("no session_uuid for Speak on %s", space.ID)
	}
	neg, err := s.Chatman.NegotiateStream(ctx, uuid)
	if err != nil {
		return nil, err
	}
	gateway, token := janusInfo(neg)
	if gateway == "" || token == "" {
		return nil, spaceError("negotiate returned no janus info: %v", neg)
	}
	periscope := s.Proxsee.PeriscopeUserID()
	session := NewSession(s, SessionParams{
		GatewayURL:      gateway,
		Token:           token,
		StreamName:      space.ID,
		SessionUUID:     uuid,
		Display:         periscope,
		PeriscopeUserID: periscope,
		RoomID:          space.ID,
		OnTrack:         opts.OnTrack,
		API:             opts.API,
	})
	if track == nil && opts.TrackFunc != nil {
		track = opts.TrackFunc(session)
	}
	if track == nil {
		_ = session.Close(ctx)
		return nil, fmt.Errorf("twitg0/voice: Speak needs a track or SpeakOptions.TrackFunc")
	}
	if err := session.Connect(ctx, ConnectOptions{Mode: ModePublish, ICEServers: opts.ICEServers, Track: track}); err != nil {
		return nil, err
	}
	if err := bookkeeping(ctx, s, session, space.ID); err != nil {
		_ = session.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return session, nil
}

// bookkeeping is what the web client does right after the SDP offer:
// unmute the speaker and announce the stream. Best effort.
func bookkeeping(ctx context.Context, s *twitg0.Spaces, session *Session, broadcastID string) error {
	if _, err := s.Chatman.UnmuteSpeaker(ctx, session.SessionUUID(), broadcastID); swallow(err) != nil {
		return err
	}
	if _, err := s.Chatman.PublishStream(ctx, session.SessionUUID(), nil); swallow(err) != nil {
		return err
	}
	return nil
}

// HostOptions are the optional parameters of Host.
type HostOptions struct {
	// ICEServers: none by default, see ConnectOptions.ICEServers.
	ICEServers []webrtc.ICEServer
	// PublishExtra is laid over the publishBroadcast payload of the
	// re-publish.
	PublishExtra map[string]any
	// OnTrack and API, see SessionParams.
	OnTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)
	API     *webrtc.API
}

// Host opens the host's voice session for a Space made by
// Spaces.CreateLiveSpace (or CreateSpace and GoLive): the creator's own
// WebRTC publish path. track is required; without live audio the Space
// needs nothing beyond CreateLiveSpace.
//
// The broadcast is reconnected first (ProxseeAPI.ReconnectHost), which
// yields fresh Janus credentials and the host's real chatman session (the
// plain join is refused with 403 for the host); that session is recorded
// for Spaces.HostSession. Then, as the web client does: a second handle
// subscribes to the host's own feed, the room is created if need be, the
// SDP offer goes out, the broadcast is published again with this session's
// publisher id (the one from GoLive belonged to a temporary session), and
// the host is unmuted and the stream announced, best effort.
func Host(ctx context.Context, s *twitg0.Spaces, created *twitg0.CreatedSpace, track webrtc.TrackLocal, opts *HostOptions) (*Session, error) {
	if opts == nil {
		opts = &HostOptions{}
	}
	if created == nil || created.BroadcastID == "" {
		return nil, spaceError("the created space has no broadcast id")
	}
	if track == nil {
		return nil, fmt.Errorf("twitg0/voice: Host needs a track")
	}
	id := created.BroadcastID
	reconnected, err := s.Proxsee.ReconnectHost(ctx, id)
	if err != nil {
		if swallow(err) != nil {
			return nil, err
		}
		reconnected = nil
	}
	// The reconnect answer overrides what createBroadcast said.
	details := map[string]any{}
	for k, v := range created.Raw {
		details[k] = v
	}
	for k, v := range reconnected {
		details[k] = v
	}
	hostBroadcast, _ := reconnected["broadcast"].(map[string]any)
	if len(hostBroadcast) == 0 {
		hostBroadcast, _ = created.Raw["broadcast"].(map[string]any)
	}
	uuid := str(details, "session_uuid")
	if uuid != "" {
		s.SetHostSession(id, uuid)
	}
	if err := s.Chatman.Initialize(ctx, str(details, "access_token")); err != nil {
		return nil, err
	}

	periscope := s.Proxsee.PeriscopeUserID()
	streamName := str(details, "stream_name")
	if streamName == "" {
		streamName = id
	}
	session := NewSession(s, SessionParams{
		GatewayURL:      str(details, "webrtc_gw_url"),
		Token:           str(details, "credential"),
		StreamName:      streamName,
		SessionUUID:     uuid,
		Display:         periscope,
		PeriscopeUserID: periscope,
		RoomID:          id,
		OnTrack:         opts.OnTrack,
		API:             opts.API,
	})
	if err := session.Connect(ctx, ConnectOptions{Mode: ModePublish, ICEServers: opts.ICEServers, Track: track, CreateRoom: true}); err != nil {
		return nil, err
	}
	fail := func(err error) (*Session, error) {
		_ = session.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	if publisher := session.PublisherID(); publisher != 0 {
		payload := map[string]any{
			"broadcast_id":               id,
			"status":                     str(hostBroadcast, "title"),
			"topics":                     []any{},
			"conversation_controls":      0,
			"mentioned_twitter_user_ids": []any{},
			"janus_publisher_id":         publisher,
			"janus_room_id":              id,
			"webrtc_handle_id":           session.Janus().HandleID(),
			"webrtc_session_id":          session.Janus().SessionID(),
		}
		for k, v := range opts.PublishExtra {
			payload[k] = v
		}
		if _, err := s.Proxsee.PublishBroadcast(ctx, payload); swallow(err) != nil {
			return fail(err)
		}
	}
	if err := bookkeeping(ctx, s, session, id); err != nil {
		return fail(err)
	}
	return session, nil
}

// ListenOptions are the optional parameters of Listen.
type ListenOptions struct {
	// ICEServers: none by default, see ConnectOptions.ICEServers.
	ICEServers []webrtc.ICEServer
	// Attempts is how often a failed negotiation is tried again, joining
	// anew each time; 3 when 0. Janus or DTLS fail now and then.
	Attempts int
	// OnTrack, see SessionParams. Unlike twifork's callback, which is
	// called once Listen has returned, it fires when the track arrives,
	// which can be before.
	OnTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)
	// API, see SessionParams.
	API *webrtc.API
}

// retryDelay is the base pause between two attempts of Listen.
var retryDelay = time.Second

// Listen joins a Space as a listener and opens a WebRTC receive session;
// the audio comes to opts.OnTrack as a pion remote track (Opus RTP). To
// listen without WebRTC, play Spaces.StreamURL.
func Listen(ctx context.Context, s *twitg0.Spaces, space *twitg0.Space, opts *ListenOptions) (*Session, error) {
	if opts == nil {
		opts = &ListenOptions{}
	}
	if space == nil {
		return nil, fmt.Errorf("twitg0/voice: nil space")
	}
	attempts := opts.Attempts
	if attempts <= 0 {
		attempts = 3
	}
	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		session, err := listenOnce(ctx, s, space, opts)
		if err == nil {
			return session, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
		if attempt+1 < attempts {
			t := time.NewTimer(retryDelay * time.Duration(attempt+1))
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			}
		}
	}
	return nil, last
}

func listenOnce(ctx context.Context, s *twitg0.Spaces, space *twitg0.Space, opts *ListenOptions) (*Session, error) {
	joined, err := s.Join(ctx, space, false, true)
	if err != nil {
		return nil, err
	}
	uuid := str(joined, "session_uuid")
	if uuid == "" {
		return nil, spaceError("join returned no session_uuid: %v", joined)
	}
	neg, err := s.Chatman.NegotiateStream(ctx, uuid)
	if err != nil {
		return nil, err
	}
	gateway, token := janusInfo(neg)
	if gateway == "" {
		return nil, spaceError("negotiate returned no janus info: %v", neg)
	}
	session := NewSession(s, SessionParams{
		GatewayURL:      gateway,
		Token:           token,
		StreamName:      space.ID,
		SessionUUID:     uuid,
		PeriscopeUserID: s.Proxsee.PeriscopeUserID(),
		RoomID:          space.ID,
		OnTrack:         opts.OnTrack,
		API:             opts.API,
	})
	if err := session.Connect(ctx, ConnectOptions{Mode: ModeListen, ICEServers: opts.ICEServers}); err != nil {
		return nil, err
	}
	return session, nil
}
