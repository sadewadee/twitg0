// Package voice is the WebRTC audio of X Spaces: speaking in a Space,
// hosting one created with spaces.Spaces.CreateSpace, and listening to one.
// It drives X's Janus gateway and a pion/webrtc peer connection; it lives
// apart from package spaces so that the WebRTC stack is only linked into
// programs that use it.
//
//	sp := spaces.New(client)
//	track, _ := webrtc.NewTrackLocalStaticSample(
//		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "twitg0")
//	sess, err := voice.Speak(ctx, sp, space, voice.SpeakOptions{AudioTrack: track})
//	defer sess.Close(ctx)
//	// write Opus frames with track.WriteSample(media.Sample{Data: frame, Duration: 20 * time.Millisecond})
//
// ICE gathers IPv4 UDP candidates on every interface except container and
// VM bridges (DefaultSettingEngine). On a host with many other interfaces,
// pass a SettingEngine that keeps only the one that reaches the internet:
//
//	se := voice.DefaultSettingEngine()
//	se.SetInterfaceFilter(func(name string) bool { return name == "eth0" })
//	sess, err := voice.Speak(ctx, sp, space, voice.SpeakOptions{AudioTrack: track, SettingEngine: se})
//
// Listening without WebRTC is simpler through the HLS stream:
// spaces.Spaces.StreamURL.
package voice

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/spaces"
)

// SpeakOptions are the parameters of Speak.
type SpeakOptions struct {
	// AudioTrack is sent once connected: Opus at 48 kHz stereo. Either it
	// or OnAudioTrack is required.
	AudioTrack webrtc.TrackLocal
	// OnAudioTrack, when AudioTrack is nil, is asked for the track with
	// the session, before the first offer.
	OnAudioTrack func(*Session) webrtc.TrackLocal
	// ICEServers default to none: direct connections. X's TURN server
	// (turns:turn.pscp.tv:443) drops the TLS connection after about a
	// minute, which kills the media path; pass servers only when a direct
	// path is not available.
	ICEServers []webrtc.ICEServer
	// SettingEngine tunes ICE gathering; nil means DefaultSettingEngine.
	SettingEngine *webrtc.SettingEngine
	// SessionUUID reuses a chatman session (after the host approved a
	// raised hand) instead of joining again.
	SessionUUID string
	// JoinAsAdmin and NoAutoJoin are passed to Spaces.Join.
	JoinAsAdmin bool
	NoAutoJoin  bool
}

// janusInfo reads the gateway credentials of a negotiate answer.
func janusInfo(neg map[string]any) (jwt, url string) {
	return jsonx.FirstNonEmpty(jsonx.Str(neg, "janus_jwt"), jsonx.Str(neg, "janusJwt")),
		jsonx.FirstNonEmpty(jsonx.Str(neg, "webrtc_gw_url"), jsonx.Str(neg, "webrtcGwUrl"))
}

// Speak joins a Space as a speaker and publishes the audio track. The
// session is unmuted and its stream announced, as the web client does
// right after the offer.
func Speak(ctx context.Context, sp *spaces.Spaces, space *spaces.Space, o SpeakOptions) (*Session, error) {
	if space == nil {
		return nil, errors.New("voice: nil space")
	}
	uuid := o.SessionUUID
	if uuid == "" {
		joined, err := sp.Join(ctx, space, &spaces.JoinOptions{AsAdmin: o.JoinAsAdmin, NoAutoJoin: o.NoAutoJoin})
		if err != nil {
			return nil, err
		}
		uuid = jsonx.Str(joined, "session_uuid")
	}
	if uuid == "" {
		return nil, core.NewErr(spaces.ErrSpace, "no session_uuid to speak in %s", space.ID)
	}
	neg, err := sp.Chatman.NegotiateStream(ctx, uuid)
	if err != nil {
		return nil, err
	}
	jwt, gw := janusInfo(neg)
	if jwt == "" || gw == "" {
		return nil, core.NewErr(spaces.ErrSpace, "negotiate returned no janus info: %v", neg)
	}
	pid := sp.Proxsee.PeriscopeUserID()
	sess := NewSession(sp.Client(), SessionOptions{
		JanusURL: gw, VidManToken: jwt, StreamName: space.ID, SessionUUID: uuid,
		Display: pid, PeriscopeUserID: pid, RoomID: space.ID,
	})
	track := o.AudioTrack
	if track == nil && o.OnAudioTrack != nil {
		track = o.OnAudioTrack(sess)
	}
	if track == nil {
		return nil, core.NewErr(spaces.ErrSpace, "Speak needs AudioTrack or OnAudioTrack")
	}
	if err := sess.Connect(ctx, ConnectOptions{ICEServers: o.ICEServers, SettingEngine: o.SettingEngine, AsPublisher: true, AudioTrack: track}); err != nil {
		sess.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	// Speakers start muted; without the unmute X treats the publisher as
	// muted. Both calls are best effort, as in the web client.
	_, _ = sp.Chatman.UnmuteSpeaker(ctx, uuid, space.ID)
	_, _ = sp.Chatman.PublishStream(ctx, uuid, nil)
	return sess, nil
}

// HostOptions are the parameters of Host.
type HostOptions struct {
	// AudioTrack is required; use CreateSpace alone when no live audio is
	// needed.
	AudioTrack webrtc.TrackLocal
	// ICEServers default to none, as for Speak.
	ICEServers []webrtc.ICEServer
	// SettingEngine tunes ICE gathering; nil means DefaultSettingEngine.
	SettingEngine *webrtc.SettingEngine
	// PublishExtra is laid over the publishBroadcast payload.
	PublishExtra map[string]any
}

// Host opens the host's voice session of a Space made by
// spaces.Spaces.CreateSpace. reconnectHost gives fresh Janus credentials
// and the host's chatman session (audiospace/join answers 403 to the host),
// which is recorded for RemoveAdmin. The room is created, the host
// publishes, the broadcast is published again with the new publisher id,
// and the host is unmuted and its stream announced.
func Host(ctx context.Context, sp *spaces.Spaces, created *spaces.CreatedSpace, o HostOptions) (*Session, error) {
	if created == nil {
		return nil, errors.New("voice: nil created space")
	}
	resp := created.Raw
	broadcast := jsonx.Map(resp, "broadcast")
	broadcastID := jsonx.FirstNonEmpty(jsonx.Str(broadcast, "id"), jsonx.Str(resp, "broadcast_id"), created.BroadcastID)
	if broadcastID == "" {
		return nil, core.NewErr(spaces.ErrSpace, "create_space response has no broadcast id")
	}
	if o.AudioTrack == nil {
		return nil, core.NewErr(spaces.ErrSpace, "Host needs an AudioTrack")
	}
	reconnected, err := sp.Proxsee.ReconnectHost(ctx, broadcastID)
	if err != nil {
		if !errors.Is(err, spaces.ErrSpace) {
			return nil, err
		}
		reconnected = map[string]any{}
	}
	details := core.Merge(resp, reconnected)
	hostBroadcast := jsonx.Map(reconnected, "broadcast")
	if len(hostBroadcast) == 0 {
		hostBroadcast = broadcast
	}
	uuid := jsonx.Str(details, "session_uuid")
	if uuid != "" {
		sp.SetHostSession(broadcastID, uuid)
	}
	if err := sp.Chatman.Initialize(ctx, jsonx.Str(details, "access_token")); err != nil {
		return nil, err
	}

	pid := sp.Proxsee.PeriscopeUserID()
	sess := NewSession(sp.Client(), SessionOptions{
		JanusURL:        jsonx.Str(details, "webrtc_gw_url"),
		VidManToken:     jsonx.Str(details, "credential"),
		StreamName:      jsonx.FirstNonEmpty(jsonx.Str(details, "stream_name"), broadcastID),
		SessionUUID:     uuid,
		Display:         pid,
		PeriscopeUserID: pid,
		RoomID:          broadcastID,
	})
	if err := sess.Connect(ctx, ConnectOptions{ICEServers: o.ICEServers, SettingEngine: o.SettingEngine, AsPublisher: true, CreateRoom: true, AudioTrack: o.AudioTrack}); err != nil {
		sess.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	// The SFU must know the room's publisher: the one registered by
	// CreateSpace belonged to a temporary session.
	if sess.PublisherID != 0 {
		payload := map[string]any{
			"broadcast_id":               broadcastID,
			"status":                     jsonx.Str(hostBroadcast, "title"),
			"topics":                     []any{},
			"conversation_controls":      0,
			"mentioned_twitter_user_ids": []any{},
			"janus_publisher_id":         sess.PublisherID,
			"janus_room_id":              broadcastID,
			"webrtc_handle_id":           sess.Janus.HandlerID,
			"webrtc_session_id":          sess.Janus.SessionID,
		}
		_, _ = sp.Proxsee.PublishBroadcast(ctx, core.Merge(payload, o.PublishExtra))
	}
	_, _ = sp.Chatman.UnmuteSpeaker(ctx, uuid, broadcastID)
	_, _ = sp.Chatman.PublishStream(ctx, uuid, nil)
	return sess, nil
}

// ListenOptions are the parameters of Listen.
type ListenOptions struct {
	// OnAudioTrack receives the room's audio when its first packet
	// arrives, which can be after Listen returned.
	OnAudioTrack func(*webrtc.TrackRemote)
	// ICEServers default to none, as for Speak.
	ICEServers []webrtc.ICEServer
	// SettingEngine tunes ICE gathering; nil means DefaultSettingEngine.
	SettingEngine *webrtc.SettingEngine
	// Attempts is how often to try; 0 means 3.
	Attempts int
}

// Listen joins a Space as a listener and receives its audio over WebRTC,
// trying again (after 1s, 2s...) when a negotiation fails. Reading the
// Opus packets of Session.RemoteAudio is up to the caller.
func Listen(ctx context.Context, sp *spaces.Spaces, space *spaces.Space, o ListenOptions) (*Session, error) {
	if space == nil {
		return nil, errors.New("voice: nil space")
	}
	attempts := o.Attempts
	if attempts <= 0 {
		attempts = 3
	}
	var lastErr error
	for attempt := range attempts {
		sess, err := listenOnce(ctx, sp, space, o)
		if err == nil {
			return sess, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		if attempt+1 < attempts {
			select {
			case <-time.After(time.Duration(1+attempt) * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return nil, lastErr
}

func listenOnce(ctx context.Context, sp *spaces.Spaces, space *spaces.Space, o ListenOptions) (*Session, error) {
	joined, err := sp.Join(ctx, space, nil)
	if err != nil {
		return nil, err
	}
	uuid := jsonx.Str(joined, "session_uuid")
	if uuid == "" {
		return nil, core.NewErr(spaces.ErrSpace, "join returned no session_uuid: %v", joined)
	}
	neg, err := sp.Chatman.NegotiateStream(ctx, uuid)
	if err != nil {
		return nil, err
	}
	jwt, gw := janusInfo(neg)
	sess := NewSession(sp.Client(), SessionOptions{
		JanusURL: gw, VidManToken: jwt, StreamName: space.ID, SessionUUID: uuid,
		PeriscopeUserID: sp.Proxsee.PeriscopeUserID(), RoomID: space.ID, OnAudioTrack: o.OnAudioTrack,
	})
	if err := sess.Connect(ctx, ConnectOptions{ICEServers: o.ICEServers, SettingEngine: o.SettingEngine}); err != nil {
		sess.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("listen: %w", err)
	}
	return sess, nil
}
