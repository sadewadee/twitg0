package spaces

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// ChatmanAPI is a client for chatman, the control plane of a running Space
// (/api/v1 on guest-cf.pscp.tv): joining, speaker requests, muting, admins,
// settings, ending the Space.
//
// Every request is authorised with a guest-service token obtained from
// proxsee and carries the chat access token of the Space in its body. The
// client therefore talks to one Space at a time: the one whose token was
// last given to Initialize. The Spaces facade takes care of that; drive two
// Spaces concurrently through two Spaces values.
//
// Every method returns the decoded response object as is.
type ChatmanAPI struct {
	c       *twitg0.Client
	proxsee *ProxseeAPI

	mu         sync.Mutex
	guestToken string
	chatToken  string
}

// Initialize obtains the guest-service token (once: it is account-scoped)
// and sets the chat access token later calls carry. The chat access token
// changes when entering or reconnecting to a Space; pass "" to keep the
// current one.
func (m *ChatmanAPI) Initialize(ctx context.Context, chatAccessToken string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.guestToken == "" {
		resp, err := m.proxsee.GetTokenForService(ctx, "guest")
		if err != nil {
			return err
		}
		token := jsonx.Str(resp, "authorization_token")
		if token == "" {
			return core.NewErr(ErrSpace, "authorizeToken returned no token: %s", spacesBrief(resp))
		}
		m.guestToken = token
	}
	if chatAccessToken != "" {
		m.chatToken = chatAccessToken
	}
	return nil
}

func (m *ChatmanAPI) post(ctx context.Context, endpoint string, payload core.Vars) (map[string]any, error) {
	m.mu.Lock()
	guest, chat := m.guestToken, m.chatToken
	m.mu.Unlock()
	if guest == "" {
		return nil, fmt.Errorf("twitg0: chatman is not initialized; call Initialize first")
	}
	body := core.Merge(payload, core.Vars{"chat_token": nil})
	if chat != "" {
		body["chat_token"] = chat
	}
	h := http.Header{}
	h.Set("Authorization", guest)
	return spacesPostJSON(ctx, m.c, chatmanHost+"/api/v1/"+endpoint, h, body)
}

// spacesNTP is the pair of NTP fields most chatman calls carry. The web
// client derives both from the UTC day of the month; replicated as is.
func spacesNTP() core.Vars {
	ntp := int64(time.Now().UTC().Day()) * 1e9
	return core.Vars{"ntpForBroadcasterFrame": ntp, "ntpForLiveFrame": ntp}
}

// spacesList makes a nil slice marshal as [] instead of null.
func spacesList[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// --- session ---

// JoinAsSpeaker joins a Space. The response holds session_uuid and
// can_auto_join.
func (m *ChatmanAPI) JoinAsSpeaker(ctx context.Context, broadcastID string, joinAsAdmin, shouldAutoJoin bool) (map[string]any, error) {
	return m.post(ctx, "audiospace/join", core.Merge(spacesNTP(), core.Vars{
		"broadcast_id":     broadcastID,
		"join_as_admin":    joinAsAdmin,
		"should_auto_join": shouldAutoJoin,
	}))
}

// NegotiateStream returns the Janus credentials of a session: janus_jwt,
// webrtc_gw_url and more.
func (m *ChatmanAPI) NegotiateStream(ctx context.Context, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/stream/negotiate", core.Vars{"session_uuid": sessionUUID})
}

// PublishStream announces the audio stream a session publishes. extra is
// added to the payload and may be nil.
func (m *ChatmanAPI) PublishStream(ctx context.Context, sessionUUID string, extra map[string]any) (map[string]any, error) {
	return m.post(ctx, "audiospace/stream/publish", core.Merge(spacesNTP(), core.Vars{"session_uuid": sessionUUID}, extra))
}

// EndStream ends the audio stream of a session.
func (m *ChatmanAPI) EndStream(ctx context.Context, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/stream/end", core.Merge(spacesNTP(), core.Vars{"session_uuid": sessionUUID}))
}

// --- moderation ---

// EndAudioSpace ends the whole Space (host or admin only).
func (m *ChatmanAPI) EndAudioSpace(ctx context.Context, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/endAudiospace", core.Vars{"broadcast_id": broadcastID})
}

// SetSpaceSettings changes who may speak, the topics and the mentioned
// accounts of a Space. Nil lists are sent empty.
func (m *ChatmanAPI) SetSpaceSettings(ctx context.Context, broadcastID string, conversationControls SpaceConversationControls, topics []any, mentionedTwitterUserIDs []string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/setAudiospaceSettings", core.Vars{
		"broadcast_id":               broadcastID,
		"conversation_controls":      int(conversationControls),
		"topics":                     spacesList(topics),
		"mentioned_twitter_user_ids": spacesList(mentionedTwitterUserIDs),
	})
}

// MuteSpeaker mutes the speaker behind a session.
func (m *ChatmanAPI) MuteSpeaker(ctx context.Context, sessionUUID, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/muteSpeaker", core.Merge(spacesNTP(), core.Vars{
		"session_uuid": sessionUUID,
		"broadcast_id": broadcastID,
	}))
}

// UnmuteSpeaker unmutes the speaker behind a session. X refuses it (403)
// from the host's side: a speaker can only unmute their own session.
func (m *ChatmanAPI) UnmuteSpeaker(ctx context.Context, sessionUUID, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/unmuteSpeaker", core.Merge(spacesNTP(), core.Vars{
		"session_uuid": sessionUUID,
		"broadcast_id": broadcastID,
	}))
}

// MuteSpace mutes every speaker of a Space (host only).
func (m *ChatmanAPI) MuteSpace(ctx context.Context, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/muteSpace", core.Merge(spacesNTP(), core.Vars{"broadcast_id": broadcastID}))
}

// UnmuteSpace lifts MuteSpace (host only).
func (m *ChatmanAPI) UnmuteSpace(ctx context.Context, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/unmuteSpace", core.Merge(spacesNTP(), core.Vars{"broadcast_id": broadcastID}))
}

// RaiseHand sends the raised-hand reaction of an active speaker session;
// emoji defaults to "✋". Listener sessions get a 403: this is a reaction,
// not the speaker request (see SubmitSpeakerRequest).
func (m *ChatmanAPI) RaiseHand(ctx context.Context, sessionUUID, broadcastID, emoji string) (map[string]any, error) {
	return m.post(ctx, "audiospace/raiseHand", core.Vars{
		"session_uuid": sessionUUID,
		"broadcast_id": broadcastID,
		"emoji":        jsonx.FirstNonEmpty(emoji, "✋"),
	})
}

// LowerHand withdraws RaiseHand.
func (m *ChatmanAPI) LowerHand(ctx context.Context, sessionUUID, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/lowerHand", core.Vars{
		"session_uuid": sessionUUID,
		"broadcast_id": broadcastID,
	})
}

// ApproveRequest approves the speaker request of a session.
func (m *ChatmanAPI) ApproveRequest(ctx context.Context, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/request/approve", core.Merge(spacesNTP(), core.Vars{"session_uuid": sessionUUID}))
}

// RejectRequest rejects the speaker request of a session.
func (m *ChatmanAPI) RejectRequest(ctx context.Context, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/request/reject", core.Vars{"session_uuid": sessionUUID})
}

// SubmitSpeakerRequest asks the host for permission to speak. The response
// holds the session_uuid the host approves.
func (m *ChatmanAPI) SubmitSpeakerRequest(ctx context.Context, broadcastID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/request/submit", core.Merge(spacesNTP(), core.Vars{"broadcast_id": broadcastID}))
}

// CancelSpeakerRequest withdraws a pending speaker request.
func (m *ChatmanAPI) CancelSpeakerRequest(ctx context.Context, broadcastID, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/request/cancel", core.Merge(spacesNTP(), core.Vars{
		"broadcast_id": broadcastID,
		"session_uuid": sessionUUID,
	}))
}

// RemoveParticipant removes accounts from a Space.
func (m *ChatmanAPI) RemoveParticipant(ctx context.Context, broadcastID string, twitterUserIDs []string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/removeParticipant", core.Merge(spacesNTP(), core.Vars{
		"broadcast_id":     broadcastID,
		"twitter_user_ids": spacesList(twitterUserIDs),
	}))
}

// AddAdmin promotes an account to co-host.
func (m *ChatmanAPI) AddAdmin(ctx context.Context, broadcastID, twitterUserID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/addAdmin", core.Merge(spacesNTP(), core.Vars{
		"broadcast_id":    broadcastID,
		"twitter_user_id": twitterUserID,
	}))
}

// RemoveAdmin demotes a co-host. sessionUUID is the host's own chatman
// session (ProxseeAPI.ReconnectHost returns it).
func (m *ChatmanAPI) RemoveAdmin(ctx context.Context, broadcastID, sessionUUID, twitterUserID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/removeAdmin", core.Merge(spacesNTP(), core.Vars{
		"broadcast_id":    broadcastID,
		"session_uuid":    sessionUUID,
		"twitter_user_id": twitterUserID,
	}))
}

// AdminInvite registers admins (host and co-hosts) in the chatman room. The
// web client calls it right after publishBroadcast with the host's own X id:
// that is what makes the host show up as the Space's admin, unmuted, for
// listeners. sessionUUID may be "".
func (m *ChatmanAPI) AdminInvite(ctx context.Context, broadcastID string, twitterUserIDs []string, sessionUUID string) (map[string]any, error) {
	return m.post(ctx, "audiospace/admin/invite", core.Vars{
		"broadcast_id":     broadcastID,
		"twitter_user_ids": spacesList(twitterUserIDs),
		"session_uuid":     sessionUUID,
	})
}

// StreamEject ejects an active publisher from the Janus audio stream. X
// wants the chatman session and all four Janus identifiers of the speaker:
// the session UUID alone is rejected with HTTP 400.
func (m *ChatmanAPI) StreamEject(ctx context.Context, sessionUUID string, webrtcHandleID, webrtcSessionID int64, janusRoomID string, janusParticipantID int64) (map[string]any, error) {
	return m.post(ctx, "audiospace/stream/eject", core.Merge(spacesNTP(), core.Vars{
		"session_uuid":         sessionUUID,
		"webrtc_handle_id":     webrtcHandleID,
		"webrtc_session_id":    webrtcSessionID,
		"janus_room_id":        janusRoomID,
		"janus_participant_id": janusParticipantID,
	}))
}

// GetCallStatus returns the call snapshot of a Space: guest sessions, their
// states and pending requests. It is the authoritative view of who is in the
// Space; AudioSpaceById's participants can lag behind.
func (m *ChatmanAPI) GetCallStatus(ctx context.Context, broadcastID string, includeNonActiveSessions bool) (map[string]any, error) {
	return m.post(ctx, "audiospace/call/status", core.Vars{
		"broadcast_id":                broadcastID,
		"include_non_active_sessions": includeNonActiveSessions,
	})
}
