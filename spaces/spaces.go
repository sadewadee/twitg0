package spaces

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// X Spaces run on three services, all driven with the session cookies and
// no API key:
//
//   - X GraphQL / REST for metadata and discovery (AudioSpaceById,
//     AudioSpaceSearch, BrowseSpaceTopics, live_video_stream/status);
//   - proxsee, the Periscope v2 API, for the broadcast lifecycle and the
//     chat tokens (ProxseeAPI);
//   - chatman, the control plane of a running Space: join, speaker
//     requests, mute, admins, settings (ChatmanAPI).
//
// The audio itself (the Janus WebRTC gateway) and the live chat WebSocket
// are not implemented; listening works through the HLS URL of GetStream.

// Spaces errors.
var (
	// ErrSpace is the kind of every Spaces failure that is not a plain X
	// API error: a refusal from proxsee or chatman, a Space that does not
	// exist, a payload without the expected token.
	ErrSpace = errors.New("space error")
	// ErrProxseeAuth: the Periscope login failed. It also matches ErrSpace.
	ErrProxseeAuth = fmt.Errorf("periscope login failed: %w", ErrSpace)
)

// SpaceState is the lifecycle state of a Space.
type SpaceState string

// The states X reports in a Space's metadata.
const (
	SpaceStateRunning   SpaceState = "Running"
	SpaceStateScheduled SpaceState = "Scheduled"
	SpaceStateEnded     SpaceState = "Ended"
	SpaceStateTimedOut  SpaceState = "TimedOut"
)

// SpaceRole is the role of a participant in a Space.
type SpaceRole string

// The participant roles.
const (
	SpaceRoleHost     SpaceRole = "host"
	SpaceRoleCohost   SpaceRole = "cohost"
	SpaceRoleSpeaker  SpaceRole = "speaker"
	SpaceRoleListener SpaceRole = "listener"
)

// SpaceSearchFilter selects the tab of a Space search.
type SpaceSearchFilter string

// The Space search tabs.
const (
	SpaceSearchTop      SpaceSearchFilter = "Top"
	SpaceSearchLive     SpaceSearchFilter = "Live"
	SpaceSearchUpcoming SpaceSearchFilter = "Upcoming"
)

// SpaceConversationControls says who may speak in a Space.
type SpaceConversationControls int

// The conversation controls, as measured against the live service.
const (
	SpaceSpeakersByApproval SpaceConversationControls = 0 // listeners request, the host approves
	SpaceSpeakersFollowed   SpaceConversationControls = 1 // accounts the host follows
	SpaceSpeakersEveryone   SpaceConversationControls = 2
)

// --- models ---

// Space is a single X Space, built from the AudioSpaceById payload.
type Space struct {
	ID                   string
	State                SpaceState
	Title                string
	MediaKey             string // resolves to the audio stream, see Spaces.GetStream
	IsAvailableForReplay bool
	CreatedAt            int64 // epoch milliseconds, like the next two
	StartedAt            int64
	ScheduledStart       int64
	HostUserID           string
	SpeakerIDs           []string
	// SharingIDs are the ids of the tweets shared into the Space, for
	// Spaces.DeleteSharing.
	SharingIDs []string
	// ChatToken is the chat token embedded in the payload; the only one
	// left once the Space has ended.
	ChatToken string

	// Raw is the audioSpace payload: metadata, participants, sharings...
	// The parts of the AudioSpaceById payload, as X sent them: Raw is the
	// whole of it.
	Metadata     map[string]any
	Participants map[string]any
	Host         map[string]any
	Chat         map[string]any
	Tweet        map[string]any
	Broadcast    map[string]any
	Sharings     []any

	Raw map[string]any `json:"-"`
}

// orEmpty returns m, or an empty map when X left the part out.
func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func newSpace(data map[string]any) *Space {
	meta := jsonx.Map(data, "metadata")
	sp := &Space{
		ID:                   jsonx.Str(meta, "rest_id"),
		State:                SpaceState(jsonx.Str(meta, "state")),
		Title:                jsonx.Str(meta, "title"),
		MediaKey:             jsonx.Str(meta, "media_key"),
		IsAvailableForReplay: jsonx.Bool(meta, "is_space_available_for_replay"),
		CreatedAt:            jsonx.Int(meta, "created_at"),
		StartedAt:            jsonx.Int(meta, "started_at"),
		ScheduledStart:       jsonx.Int(meta, "scheduled_start"),
		ChatToken:            jsonx.Str(data, "chat", "chat_token"),
		Metadata:             orEmpty(meta),
		Participants:         orEmpty(jsonx.Map(data, "participants")),
		Host:                 orEmpty(jsonx.Map(data, "host")),
		Chat:                 orEmpty(jsonx.Map(data, "chat")),
		Tweet:                orEmpty(jsonx.Map(data, "tweet")),
		Broadcast:            orEmpty(jsonx.Map(data, "broadcast")),
		Sharings:             jsonx.Slice(data, "sharings", "items"),
		Raw:                  data,
	}
	// X has moved the user ids around: the creator sits under the
	// metadata on payloads that carry no `host`, and participants carry
	// their id either on the user result or next to it.
	sp.HostUserID = jsonx.FirstNonEmpty(
		jsonx.Str(data, "host", "user_results", "result", "rest_id"),
		jsonx.Str(data, "host", "rest_id"),
		jsonx.Str(meta, "creator_results", "result", "rest_id"),
	)
	speakers := jsonx.Slice(data, "participants", "speakers")
	for i := range speakers {
		id := jsonx.FirstNonEmpty(
			jsonx.Str(speakers, i, "user_results", "result", "rest_id"),
			jsonx.Str(speakers, i, "user_results", "rest_id"),
		)
		if id != "" {
			sp.SpeakerIDs = append(sp.SpeakerIDs, id)
		}
	}
	sharings := jsonx.Slice(data, "sharings", "items")
	for i := range sharings {
		if id := jsonx.Str(sharings, i, "sharing_id"); id != "" {
			sp.SharingIDs = append(sp.SharingIDs, id)
		}
	}
	return sp
}

// IsLive reports whether the Space is running.
func (sp *Space) IsLive() bool { return sp.State == SpaceStateRunning }

// IsScheduled reports whether the Space is scheduled and not started yet.
func (sp *Space) IsScheduled() bool { return sp.State == SpaceStateScheduled }

func (sp *Space) String() string {
	return fmt.Sprintf("<Space id=%q state=%q title=%q>", sp.ID, sp.State, sp.Title)
}

// SpaceStream is the audio stream of a Space, from
// live_video_stream/status/{media_key}.
type SpaceStream struct {
	SessionID             string
	SourceLocation        string
	NoRedirectPlaybackURL string
	ChatToken             string
	StreamType            string

	Raw map[string]any `json:"-"`
}

func newSpaceStream(data map[string]any) *SpaceStream {
	return &SpaceStream{
		SessionID:             jsonx.Str(data, "session_id"),
		SourceLocation:        jsonx.Str(data, "source", "location"),
		NoRedirectPlaybackURL: jsonx.Str(data, "source", "noRedirectPlaybackUrl"),
		ChatToken:             jsonx.Str(data, "chatToken"),
		StreamType:            jsonx.Str(data, "source", "stream_type"),
		Raw:                   data,
	}
}

// HLSURL is the best playable HLS (m3u8) URL of the stream, "" when there is
// none. It plays in any HLS client, e.g. `ffmpeg -i <url> out.m4a`.
func (st *SpaceStream) HLSURL() string {
	return jsonx.FirstNonEmpty(st.NoRedirectPlaybackURL, st.SourceLocation)
}

// ChatMessage is one entry of a Space's chat: a message someone typed, or a
// control event (join, presence...).
type ChatMessage struct {
	Type        string
	Sender      map[string]any
	Body        string // the text; "" for events
	Timestamp   int64
	SessionUUID string
	// Kind is "text" for plain messages, "event" for control events, or
	// the type the message body declares (X's numeric enum, 1 = chat).
	Kind string

	Raw map[string]any `json:"-"`
}

// spacesOr is Python's `a or b or c`: the first truthy value, else the last.
func spacesOr(vals ...any) any {
	for _, v := range vals {
		if n, ok := v.(json.Number); ok {
			if f, err := n.Float64(); err == nil && f == 0 {
				continue
			}
		}
		if !jsonx.IsEmpty(v) {
			return v
		}
	}
	return vals[len(vals)-1]
}

// spacesText renders a JSON value as text: strings as they are, anything
// else in its JSON form.
func spacesText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// newChatMessage parses a chatapi v1 message. The payload is a JSON string
// inside the JSON, and so is its body.
func newChatMessage(raw map[string]any) *ChatMessage {
	payload := raw["payload"]
	if s, ok := payload.(string); ok {
		payload, _ = jsonx.Decode([]byte(s))
	}
	pm, _ := payload.(map[string]any)

	var text any
	var parsed map[string]any
	kind := ""
	switch body := pm["body"].(type) {
	case string:
		if v, err := jsonx.Decode([]byte(body)); err == nil {
			parsed, _ = v.(map[string]any)
		}
		if parsed == nil {
			text, kind = body, "text"
			break
		}
		// Normal chat messages also encode their body as a JSON object;
		// only objects without a textual payload are control events.
		text = spacesOr(parsed["body"], parsed["text"], parsed["message"])
		fallback := "text"
		if text == nil {
			fallback = "event"
		}
		kind = spacesText(spacesOr(parsed["type"], fallback))
	case map[string]any:
		text = spacesOr(body["text"], body["body"], body["message"])
		kind = spacesText(spacesOr(body["kind"], body["type"], "text"))
	}

	msg := &ChatMessage{
		Type:        spacesText(spacesOr(raw["type"], pm["type"], "message")),
		Sender:      jsonx.Map(pm, "sender"),
		Timestamp:   jsonx.Int([]any{spacesOr(raw["timestamp"], pm["timestamp"])}, 0),
		SessionUUID: jsonx.FirstNonEmpty(jsonx.Str(pm, "session_uuid"), jsonx.Str(parsed, "session_uuid")),
		Kind:        kind,
		Raw:         raw,
	}
	if len(msg.Sender) == 0 {
		msg.Sender = jsonx.Map(raw, "sender")
	}
	if text != nil {
		msg.Body = spacesText(text)
	}
	return msg
}

// SpaceChat is the chat of a Space, as connected by Spaces.Chat. History
// works for live Spaces and for recorded replays; Listen and Send use the
// live WebSocket that a live Space offers. Close it when done.
type SpaceChat struct {
	ChatToken   string
	Endpoint    string // base URL of the chat service holding the room
	RoomID      string
	AccessToken string
	// ReadOnly is set for replays and for accounts that are not
	// participants.
	ReadOnly bool

	Raw map[string]any `json:"-"`

	proxsee *ProxseeAPI

	mu    sync.Mutex
	ws    chatConn // the live-chat WebSocket, see Connect
	wsErr error    // why it could not be opened
}

// History reads a page of chat messages; limit <= 0 asks for 1000. The
// endpoint answers 404 for about a minute after a Space was created.
//
// twifork returns the bare list of messages. The page here also carries the
// `cursor` of the response as NextCursor, which twifork drops.
func (ch *SpaceChat) History(ctx context.Context, cursor string, limit int) (*twitg0.Result[*ChatMessage], error) {
	if ch.proxsee == nil || ch.Endpoint == "" || ch.AccessToken == "" {
		return nil, core.NewErr(ErrSpace, "chat has no endpoint or access token; get it from Spaces.Chat")
	}
	if limit <= 0 {
		limit = 1000
	}
	data, err := ch.proxsee.GetChatHistory(ctx, ch.Endpoint, ch.AccessToken, &ChatHistoryOptions{Cursor: cursor, Limit: limit})
	if err != nil {
		return nil, err
	}
	raw := jsonx.Slice(data, "messages")
	messages := make([]*ChatMessage, 0, len(raw))
	for i := range raw {
		if m := jsonx.Map(raw, i); m != nil {
			messages = append(messages, newChatMessage(m))
		}
	}
	return core.NewResult(messages, 0, jsonx.Str(data, "cursor"), "", func(ctx context.Context, cur string) (*twitg0.Result[*ChatMessage], error) {
		return ch.History(ctx, cur, limit)
	}), nil
}

// CreatedSpace is the outcome of Spaces.CreateSpace: the broadcast and the
// credentials of its host.
type CreatedSpace struct {
	// BroadcastID is the id of the Space, the one every other method takes.
	BroadcastID string
	// AccessToken is the host's chat access token for chatman.
	AccessToken string
	// Credential and WebRTCGatewayURL open the Janus session of the host.
	Credential       string
	WebRTCGatewayURL string
	StreamName       string
	RoomID           string
	HostTwitterID    string

	// Raw is the createBroadcast response.
	Raw map[string]any `json:"-"`
}

func newCreatedSpace(resp map[string]any) *CreatedSpace {
	return &CreatedSpace{
		BroadcastID:      jsonx.FirstNonEmpty(jsonx.Str(resp, "broadcast", "id"), jsonx.Str(resp, "broadcast_id")),
		AccessToken:      jsonx.Str(resp, "access_token"),
		Credential:       jsonx.Str(resp, "credential"),
		WebRTCGatewayURL: jsonx.Str(resp, "webrtc_gw_url"),
		StreamName:       jsonx.Str(resp, "stream_name"),
		RoomID:           jsonx.Str(resp, "room_id"),
		HostTwitterID:    jsonx.Str(resp, "broadcast", "twitter_id"),
		Raw:              resp,
	}
}

// --- facade ---

// Spaces is the entry point for X Spaces: discovery, the audio stream URL,
// chat history, scheduling and ending Spaces, and moderation.
//
// A Spaces value caches the Periscope logins of the account (Proxsee and
// Chatman each log in on their own, as in twifork), and its Chatman carries
// the chat token of one Space at a time: the one a method that resolves it
// (Join, RequestToSpeak, GetCallStatus, MuteSpace, SetSpaceSettings,
// AddAdmin, RemoveAdmin, Approve and Reject with a Space id) was last called
// for. The per-session calls (MuteSpeaker, RaiseHand, RemoveParticipant...)
// go out with whatever token it holds, so call one of the former for the
// Space first. Keep the value around for a series of calls, and get a new
// one from New after switching accounts.
type Spaces struct {
	// Proxsee and Chatman are the two Periscope APIs underneath, for the
	// calls the facade has no shortcut for.
	Proxsee *ProxseeAPI
	Chatman *ChatmanAPI

	c *twitg0.Client

	mu sync.Mutex
	// retryDelay is the base back-off of EndSpace, speakerWait the default
	// timeout of WaitForSpeaker.
	retryDelay  time.Duration
	speakerWait time.Duration
	// chats are the chats Chat opened, for Close.
	chats []*SpaceChat
	// hostSessions are the host's chatman sessions by broadcast id, as
	// recorded by the voice package's Host; RemoveAdmin falls back to them.
	hostSessions map[string]string
}

// New returns the entry point for X Spaces. The value is cached on the
// client, so the Periscope login behind it is done once; SetCookies and
// ClearCookies drop it, so a login never outlives an account switch.
func New(c *twitg0.Client) *Spaces {
	return core.From(c).Ext(spacesKey{}, func() any {
		return &Spaces{
			Proxsee: &ProxseeAPI{c: c},
			// As in twifork, chatman logs in to proxsee on its own.
			Chatman:     &ChatmanAPI{c: c, proxsee: &ProxseeAPI{c: c}},
			c:           c,
			retryDelay:  time.Second,
			speakerWait: 120 * time.Second,
		}
	}).(*Spaces)
}

// spacesKey is the Session.Ext key of the cached Spaces handle.
type spacesKey struct{}

// spacesExtractID accepts a bare Space id or an x.com/i/spaces/<id> URL.
// twifork keeps whatever follows the last slash; a query string, a fragment
// and the /peek suffix of a share link are dropped here on top of that, as
// they are never part of an id.
func spacesExtractID(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexAny(v, "?#"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimSuffix(strings.TrimRight(v, "/"), "/peek")
	if i := strings.LastIndex(v, "/"); i >= 0 {
		v = v[i+1:]
	}
	return v
}

func spacesSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// --- metadata / discovery ---

// GetSpace fetches a Space by its 13-character id or its URL, replays and
// listeners included.
func (s *Spaces) GetSpace(ctx context.Context, spaceID string) (*Space, error) {
	return s.GetSpaceWith(ctx, spaceID, true, true)
}

// GetSpaceByURL is GetSpace, under the name twifork has for URLs.
func (s *Spaces) GetSpaceByURL(ctx context.Context, spaceURL string) (*Space, error) {
	return s.GetSpace(ctx, spaceURL)
}

// GetSpaceWith is GetSpace with control over the withReplays and
// withListeners query flags.
//
// A Space X does not know is an ErrSpace when the answer has no audioSpace
// at all. When X answers with an empty one, the Space comes back empty (no
// ID), as in twifork. Errors in a 200 body are not looked at.
func (s *Spaces) GetSpaceWith(ctx context.Context, spaceID string, withReplays, withListeners bool) (*Space, error) {
	id := spacesExtractID(spaceID)
	resp, _, err := core.From(s.c).GQLGet(ctx, api.GQLAudioSpaceById, core.Vars{
		"id":                          id,
		"isMetatagsQuery":             false,
		"withReplays":                 withReplays,
		"withListeners":               withListeners,
		"withSuperFollowsUserFields":  true,
		"withSuperFollowsTweetFields": true,
		"withBirdwatchPivots":         false,
		"withDownvotePerspective":     false,
		"withReactionsMetadata":       false,
		"withReactionsPerspective":    false,
		"withScheduledSpaces":         true,
	}, api.AudioSpaceFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, ok := jsonx.Dig(resp, "data", "audioSpace").(map[string]any)
	if !ok {
		return nil, core.NewErr(ErrSpace, "space not found: %s", id)
	}
	return newSpace(data), nil
}

// SearchOptions are the optional settings of Spaces.Search; nil means the
// defaults.
type SearchOptions struct {
	// Filter is the tab to search; SpaceSearchLive when empty.
	Filter SpaceSearchFilter
	// IDsOnly skips the hydration of the results. X's search payload only
	// carries the id of each Space, so the Spaces come back with their ID
	// alone, for one request in total. twifork hydrates by default
	// (`hydrate=False` is its way to ask for this).
	IDsOnly bool
}

// Search searches Spaces.
//
// X's search payload only carries the id of each Space. By default the ids
// are resolved through GetSpace, concurrently, so that Title, State and the
// rest are populated; see SearchOptions.IDsOnly.
//
// A 200 answer without results is an empty list, also when its body carries
// `errors`.
func (s *Spaces) Search(ctx context.Context, query string, opts *SearchOptions) ([]*Space, error) {
	if opts == nil {
		opts = &SearchOptions{}
	}
	filter := opts.Filter
	if filter == "" {
		filter = SpaceSearchLive
	}
	// The web client runs this query as a POST; a GET answers 404.
	resp, _, err := core.From(s.c).GQLPost(ctx, api.GQLAudioSpaceSearch, core.Vars{"filter": string(filter), "query": query}, nil, nil)
	if err != nil {
		return nil, err
	}
	var spaces []*Space
	sections := jsonx.Slice(resp, "data", "search_by_raw_query", "audio_spaces_grouped_by_section", "sections")
	for i := range sections {
		items := jsonx.Slice(sections, i, "items")
		for j := range items {
			data := jsonx.Map(items, j, "space")
			if len(data) == 0 {
				continue
			}
			// The id sits under `metadata`, or directly on the item.
			meta := jsonx.Map(data, "metadata")
			if len(meta) == 0 {
				meta = data
			}
			spaces = append(spaces, newSpace(map[string]any{"metadata": meta}))
		}
	}
	if opts.IDsOnly {
		return spaces, nil
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, sp := range spaces {
		if sp.ID == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			// A live result can end or vanish between the search and
			// this lookup: keep its id rather than dropping it.
			if full, err := s.GetSpace(ctx, sp.ID); err == nil {
				spaces[i] = full
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return spaces, nil
}

// Topics lists the topic categories a Space can be tagged with.
func (s *Spaces) Topics(ctx context.Context) ([]map[string]any, error) {
	resp, _, err := core.From(s.c).GQLGet(ctx, api.GQLBrowseSpaceTopics, core.Vars{}, nil, nil)
	if err != nil {
		return nil, err
	}
	raw := jsonx.Slice(resp, "data", "browse_space_topics", "categories")
	out := make([]map[string]any, 0, len(raw))
	for i := range raw {
		if m := jsonx.Map(raw, i); m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// --- stream (HLS listening / replay) ---

// GetStream resolves a media key (Space.MediaKey) to its stream: the HLS
// URL and the chat token. An ended Space without a replay answers 404.
func (s *Spaces) GetStream(ctx context.Context, mediaKey string) (*SpaceStream, error) {
	q := url.Values{}
	q.Set("client", "web")
	q.Set("use_syndication_guest_id", "false")
	q.Set("cookie_set_host", api.Domain)
	data, _, err := core.From(s.c).Get(ctx, fmt.Sprintf(api.V11LiveVideoStreamStatus, url.PathEscape(mediaKey)), &core.Call{Query: q})
	if err != nil {
		return nil, err
	}
	stream := jsonx.Map(data)
	if stream == nil {
		return nil, core.NewErr(ErrSpace, "live_video_stream/status returned no stream for %s", mediaKey)
	}
	return newSpaceStream(stream), nil
}

// StreamURL is the HLS (m3u8) URL of a live or replayable Space, "" when
// the Space has no stream.
func (s *Spaces) StreamURL(ctx context.Context, space *Space) (string, error) {
	if space == nil || space.MediaKey == "" {
		return "", nil
	}
	stream, err := s.GetStream(ctx, space.MediaKey)
	if err != nil {
		return "", err
	}
	return stream.HLSURL(), nil
}

// --- create / end ---

// CreateSpaceOptions are the optional settings of Spaces.CreateSpace.
type CreateSpaceOptions struct {
	Description string
	Topics      []any
	// NarrowCastSpaceType: 0 = everyone, 1 = employees, 2 = subscribers.
	NarrowCastSpaceType  int
	AvailableForReplay   bool
	AvailableForClipping bool
	// ScheduledStart schedules the Space instead of starting it now.
	ScheduledStart time.Time
	Languages      []string
	Region         string // "us-west-1" when empty
	// ExtraMetadata is laid over the createBroadcast payload.
	ExtraMetadata map[string]any
}

// CreateSpace creates a Space.
//
// With opts.ScheduledStart set the Space is scheduled and complete after
// this call. Without it the broadcast is created but not live yet: going
// live takes a Janus room with a registered publisher, which is the WebRTC
// part this package does not implement. Open that room with the returned
// credentials and your own WebRTC stack, then call PublishSpace; or drop
// the broadcast with EndSpace.
func (s *Spaces) CreateSpace(ctx context.Context, title string, controls SpaceConversationControls, opts *CreateSpaceOptions) (*CreatedSpace, error) {
	if opts == nil {
		opts = &CreateSpaceOptions{}
	}
	var start int64 // epoch milliseconds, as the web client sends it
	if !opts.ScheduledStart.IsZero() {
		start = opts.ScheduledStart.UnixMilli()
	}
	metadata := core.Merge(spacesDefaultMetadata, core.Vars{
		"title":                           title,
		"description":                     opts.Description,
		"topics":                          spacesList(opts.Topics),
		"conversation_controls":           int(controls),
		"narrow_cast_space_type":          opts.NarrowCastSpaceType,
		"is_space_available_for_replay":   opts.AvailableForReplay,
		"is_space_available_for_clipping": opts.AvailableForClipping,
		"scheduled_start_time":            start,
		"languages":                       spacesList(opts.Languages),
		"region":                          jsonx.FirstNonEmpty(opts.Region, "us-west-1"),
	}, opts.ExtraMetadata)
	if err := s.Proxsee.Login(ctx, true); err != nil {
		return nil, err
	}
	resp, err := s.Proxsee.CreateBroadcast(ctx, metadata)
	if err != nil {
		return nil, err
	}
	return newCreatedSpace(resp), nil
}

// PublishSpaceParams describes the Janus publisher a Space goes live with,
// see Spaces.PublishSpace.
type PublishSpaceParams struct {
	Title                string // sent as the broadcast status
	Topics               []any
	ConversationControls SpaceConversationControls
	// The identifiers of the host's Janus session: the session, the
	// videoroom handle attached to it, and the publisher id the room
	// answered the join with.
	WebRTCSessionID  int64
	WebRTCHandleID   int64
	JanusPublisherID int64
	// Extra is laid over the publishBroadcast payload.
	Extra map[string]any
}

// PublishSpace takes a created Space live. proxsee answers 500 unless the
// Janus room of the broadcast exists and has the publisher named in p, so
// this is only useful together with a WebRTC stack (see CreateSpace).
//
// It then registers the host as the Space's admin in chatman, as the web
// client does: without that the host shows up muted and listeners hear
// nothing.
func (s *Spaces) PublishSpace(ctx context.Context, created *CreatedSpace, p PublishSpaceParams) error {
	if created == nil || created.BroadcastID == "" {
		return fmt.Errorf("twitg0: the created space has no broadcast id")
	}
	id := created.BroadcastID
	_, err := s.Proxsee.PublishBroadcast(ctx, core.Merge(core.Vars{
		"broadcast_id":               id,
		"status":                     p.Title,
		"topics":                     spacesList(p.Topics),
		"conversation_controls":      int(p.ConversationControls),
		"mentioned_twitter_user_ids": []any{},
		"janus_publisher_id":         p.JanusPublisherID,
		"janus_room_id":              id,
		"webrtc_handle_id":           p.WebRTCHandleID,
		"webrtc_session_id":          p.WebRTCSessionID,
	}, p.Extra))
	if err != nil {
		return err
	}
	// Best effort: the Space is live either way.
	err = s.Chatman.Initialize(ctx, created.AccessToken)
	if err == nil {
		host := jsonx.FirstNonEmpty(created.HostTwitterID, s.Proxsee.TwitterID())
		_, err = s.Chatman.AdminInvite(ctx, id, []string{host}, "")
	}
	if err != nil && !errors.Is(err, ErrSpace) {
		return err
	}
	return nil
}

// EndSpace ends a Space, given its id (the broadcast id of CreateSpace is
// the same id). The chatman call closes the audio space, the proxsee call
// tears the broadcast down.
//
// A refusal from proxsee, a failed Periscope login included, is not
// reported: a broadcast that has already ended commonly rejects the call. Transport failures are retried twice,
// since a dropped connection would otherwise leave a real Space running.
func (s *Spaces) EndSpace(ctx context.Context, spaceID string) error {
	id := spacesExtractID(spaceID)
	if id == "" {
		return fmt.Errorf("twitg0: empty space id")
	}
	s.endAudioSpace(ctx, id)
	for attempt := 0; ; attempt++ {
		_, err := s.Proxsee.EndBroadcast(ctx, id)
		var apiErr *twitg0.APIError
		switch {
		case err == nil:
			return nil
		case errors.Is(err, ErrSpace): // includes ErrProxseeAuth, as in twifork
			return nil
		case errors.As(err, &apiErr), attempt == 2, ctx.Err() != nil:
			return err
		}
		if err := spacesSleep(ctx, s.retryDelay*time.Duration(attempt+1)); err != nil {
			return err
		}
	}
}

// endAudioSpace closes the chat side of a Space. It must never get in the
// way of the authoritative endBroadcast: resolving the metadata and the
// stream can fail while a new Space is still propagating.
func (s *Spaces) endAudioSpace(ctx context.Context, id string) {
	space, err := s.GetSpace(ctx, id)
	if err != nil || space.MediaKey == "" {
		return
	}
	stream, err := s.GetStream(ctx, space.MediaKey)
	if err != nil || stream.ChatToken == "" {
		return
	}
	// The token goes in as the stream reports it, not exchanged.
	if s.Chatman.Initialize(ctx, stream.ChatToken) == nil {
		_, _ = s.Chatman.EndAudioSpace(ctx, id)
	}
}

// CancelScheduledSpace cancels a scheduled Space.
func (s *Spaces) CancelScheduledSpace(ctx context.Context, broadcastID string) error {
	_, err := s.Proxsee.CancelScheduledSpace(ctx, spacesExtractID(broadcastID))
	return err
}

// GetScheduledSpaces lists the account's scheduled Spaces. Each item is a
// broadcast: id, state ("NOT_STARTED"), scheduled_start, media_key and more.
func (s *Spaces) GetScheduledSpaces(ctx context.Context) ([]map[string]any, error) {
	if err := s.Proxsee.Login(ctx, true); err != nil {
		return nil, err
	}
	resp, err := s.Proxsee.GetScheduledSpaces(ctx)
	if err != nil {
		return nil, err
	}
	raw := jsonx.Slice(resp, "broadcasts")
	out := make([]map[string]any, 0, len(raw))
	for i := range raw {
		b := jsonx.Map(raw, i)
		if b == nil {
			continue
		}
		if inner := jsonx.Map(b, "broadcast"); len(inner) > 0 {
			b = inner
		}
		out = append(out, b)
	}
	return out, nil
}

// --- chatman session ---

// chatToken resolves the chat token of a Space: the one of its stream, or
// the one embedded in the Space payload. Ended Spaces answer 404 on
// live_video_stream/status and only have the latter, so a failing stream
// lookup only matters when the payload has none.
func (s *Spaces) chatToken(ctx context.Context, space *Space) (string, error) {
	if space == nil {
		return "", fmt.Errorf("twitg0: nil space")
	}
	token := ""
	if space.MediaKey != "" {
		if stream, err := s.GetStream(ctx, space.MediaKey); err == nil {
			token = stream.ChatToken
		}
	}
	if token = jsonx.FirstNonEmpty(token, space.ChatToken); token == "" {
		return "", core.NewErr(ErrSpace, "could not resolve chat token for space")
	}
	return token, nil
}

// ensureChatman resolves the chat token of a Space, makes chatman carry it
// and returns the Space's id.
func (s *Spaces) ensureChatman(ctx context.Context, space *Space) (string, error) {
	if space == nil {
		return "", fmt.Errorf("twitg0: nil space")
	}
	if space.ID == "" {
		return "", core.NewErr(ErrSpace, "Space has no id")
	}
	token, err := s.chatToken(ctx, space)
	if err != nil {
		return "", err
	}
	// The chat token of the stream has to be exchanged through accessChat
	// for the chatman access token: chatman answers `invalid secretvalue`
	// to the raw one.
	exchanged, err := s.Proxsee.AccessChat(ctx, token)
	switch {
	case err == nil:
		token = jsonx.FirstNonEmpty(jsonx.Str(exchanged, "access_token"), token)
	case !errors.Is(err, ErrSpace):
		return "", err
	}
	if err := s.Chatman.Initialize(ctx, token); err != nil {
		return "", err
	}
	return space.ID, nil
}

// chatmanFor is ensureChatman for a Space id or URL.
func (s *Spaces) chatmanFor(ctx context.Context, spaceID string) (string, error) {
	space, err := s.GetSpace(ctx, spaceID)
	if err != nil {
		return "", err
	}
	return s.ensureChatman(ctx, space)
}

// moderate points chatman at a Space and runs one call against it.
func (s *Spaces) moderate(ctx context.Context, spaceID string, fn func(id string) (map[string]any, error)) error {
	id, err := s.chatmanFor(ctx, spaceID)
	if err != nil {
		return err
	}
	_, err = fn(id)
	return err
}

// JoinOptions are the optional settings of Spaces.Join; nil means the
// defaults.
type JoinOptions struct {
	// AsAdmin joins as an admin (co-host).
	AsAdmin bool
	// NoAutoJoin turns off should_auto_join, which twifork sends as true.
	NoAutoJoin bool
}

// Join joins a Space and returns chatman's answer: session_uuid,
// can_auto_join and more. The session id is what the speaker and hand
// methods take. Joining does not carry audio by itself; listen through
// StreamURL.
func (s *Spaces) Join(ctx context.Context, space *Space, opts *JoinOptions) (map[string]any, error) {
	if opts == nil {
		opts = &JoinOptions{}
	}
	id, err := s.ensureChatman(ctx, space)
	if err != nil {
		return nil, err
	}
	return s.Chatman.JoinAsSpeaker(ctx, id, opts.AsAdmin, !opts.NoAutoJoin)
}

// RequestToSpeak asks to become a speaker and returns the session id the
// host approves (see Approve). It works on Spaces that take requests
// (SpaceSpeakersByApproval); where everyone may speak X answers 403, the
// request being pointless.
func (s *Spaces) RequestToSpeak(ctx context.Context, space *Space) (string, error) {
	id, err := s.ensureChatman(ctx, space)
	if err != nil {
		return "", err
	}
	resp, err := s.Chatman.SubmitSpeakerRequest(ctx, id)
	if err != nil {
		return "", err
	}
	uuid := jsonx.Str(resp, "session_uuid")
	if uuid == "" {
		return "", core.NewErr(ErrSpace, "the speaker request returned no session_uuid: %s", spacesBrief(resp))
	}
	return uuid, nil
}

// CancelSpeakerRequest withdraws a pending speaker request. Like the
// other per-session calls it goes out with the chat token Chatman holds.
func (s *Spaces) CancelSpeakerRequest(ctx context.Context, spaceID, sessionUUID string) error {
	_, err := s.Chatman.CancelSpeakerRequest(ctx, spacesExtractID(spaceID), sessionUUID)
	return err
}

// spaceSessionSpeaker is the session_state of an approved speaker in
// call/status.
const spaceSessionSpeaker = 4

// WaitForSpeakerOptions are the optional settings of Spaces.WaitForSpeaker.
type WaitForSpeakerOptions struct {
	Timeout  time.Duration // 120 seconds when zero
	Interval time.Duration // 3 seconds when zero
}

// WaitForSpeaker polls the call status until the session has become a
// speaker, that is until the host approved its request, and returns the
// guest session. It returns nil, nil when the timeout runs out first, as
// twifork does; a Space that cannot be queried at the moment is retried.
// The Space is resolved afresh on every poll.
func (s *Spaces) WaitForSpeaker(ctx context.Context, spaceID, sessionUUID string, opts *WaitForSpeakerOptions) (map[string]any, error) {
	if opts == nil {
		opts = &WaitForSpeakerOptions{}
	}
	timeout, interval := opts.Timeout, opts.Interval
	if timeout <= 0 {
		timeout = s.speakerWait
	}
	if interval <= 0 {
		interval = 3 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := s.GetCallStatus(ctx, spaceID)
		if err != nil && !errors.Is(err, ErrSpace) {
			return nil, err
		}
		guests := jsonx.Slice(status, "guest_sessions")
		for i := range guests {
			if jsonx.Str(guests, i, "session_uuid") == sessionUUID && jsonx.Int(guests, i, "session_state") == spaceSessionSpeaker {
				return jsonx.Map(guests, i), nil
			}
		}
		if err := spacesSleep(ctx, interval); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// GetCallStatus returns the call snapshot of a Space: guest sessions, their
// states, pending speaker requests. Prefer it to Space's participants,
// which can lag behind.
func (s *Spaces) GetCallStatus(ctx context.Context, spaceID string) (map[string]any, error) {
	id, err := s.chatmanFor(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	return s.Chatman.GetCallStatus(ctx, id, true)
}

// --- chat ---

// Chat connects to the chat of a Space, live or replay: it resolves the
// chat token and calls SpaceChat.Connect. Close the chat when done; Close
// on the Spaces value closes every chat it opened.
func (s *Spaces) Chat(ctx context.Context, space *Space) (*SpaceChat, error) {
	token, err := s.chatToken(ctx, space)
	if err != nil {
		return nil, err
	}
	ch := &SpaceChat{ChatToken: token, proxsee: s.Proxsee}
	if err := ch.Connect(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.chats = append(s.chats, ch)
	s.mu.Unlock()
	return ch, nil
}

// Close closes the live-chat WebSockets of the chats Chat opened. The
// Spaces value stays usable.
func (s *Spaces) Close() error {
	s.mu.Lock()
	chats := s.chats
	s.chats = nil
	s.mu.Unlock()
	var errs []error
	for _, ch := range chats {
		errs = append(errs, ch.Close())
	}
	return errors.Join(errs...)
}

// LiveChatOptions are the optional parameters of Spaces.StreamLiveChat.
type LiveChatOptions struct {
	SessionID string
	Cursor    string
	// Replay reads the chat log of an ended Space, paged by Cursor,
	// instead of following a live one.
	Replay bool
}

// StreamLiveChat follows the chat of a Space through the web client's
// /live-chat HTTP stream and yields its events (userId, controlType...) as
// they arrive, until the stream ends, ctx is done or the loop breaks. A
// failure is yielded as the last pair.
//
// X gates this endpoint behind feature flags and it is not reliably
// reachable; SpaceChat.History is the dependable way to read a chat.
func (s *Spaces) StreamLiveChat(ctx context.Context, spaceID string, opts *LiveChatOptions) iter.Seq2[map[string]any, error] {
	return func(yield func(map[string]any, error) bool) {
		body, err := s.openLiveChat(ctx, spaceID, opts)
		if err != nil {
			yield(nil, err)
			return
		}
		defer body.Close()
		rd := bufio.NewReader(body)
		for {
			line, err := rd.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				// One JSON object per line; anything else is noise.
				if v, jerr := jsonx.Decode(line); jerr == nil {
					if event, ok := v.(map[string]any); ok && len(event) > 0 && !yield(event, nil) {
						return
					}
				}
			}
			if err != nil {
				if err != io.EOF {
					yield(nil, err)
				}
				return
			}
		}
	}
}

// openLiveChat sends the /live-chat request and returns the body to read
// the stream from. session.request reads whole bodies, so the request is
// built here.
func (s *Spaces) openLiveChat(ctx context.Context, spaceID string, opts *LiveChatOptions) (io.ReadCloser, error) {
	id := spacesExtractID(spaceID)
	if id == "" {
		return nil, fmt.Errorf("twitg0: empty space id")
	}
	if opts == nil {
		opts = &LiveChatOptions{}
	}
	q := url.Values{}
	q.Set("broadcastId", id)
	q.Set("sessionId", opts.SessionID)
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Replay {
		q.Set("replay", "1")
	}
	c := s.c
	if err := core.From(c).EnsureTransaction(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api.V11LiveChat+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	// /live-chat wants the same client transaction header as the API (401
	// without it) plus the CSRF token, which the base headers carry.
	tid, err := core.From(c).TransactionID(http.MethodGet, req.URL.Path)
	if err != nil {
		return nil, err
	}
	req.Header = core.From(c).Headers()
	req.Header.Set("X-Client-Transaction-Id", tid)
	if ch := core.From(c).CookieHeader(); ch != "" {
		req.Header.Set("Cookie", ch)
	}
	resp, err := core.From(c).Transport().Do(req)
	if err != nil {
		return nil, err
	}
	core.From(c).StoreResponseCookies(resp)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		e := core.NewErr(ErrSpace, "/live-chat returned HTTP %d", resp.StatusCode)
		e.StatusCode, e.Header = resp.StatusCode, resp.Header
		return nil, e
	}
	return resp.Body, nil
}

// --- moderation ---

// MuteSpace mutes every speaker of a Space (host only).
func (s *Spaces) MuteSpace(ctx context.Context, spaceID string) error {
	return s.moderate(ctx, spaceID, func(id string) (map[string]any, error) {
		return s.Chatman.MuteSpace(ctx, id)
	})
}

// UnmuteSpace lifts MuteSpace (host only).
func (s *Spaces) UnmuteSpace(ctx context.Context, spaceID string) error {
	return s.moderate(ctx, spaceID, func(id string) (map[string]any, error) {
		return s.Chatman.UnmuteSpace(ctx, id)
	})
}

// SetSpaceSettings changes who may speak in a Space.
func (s *Spaces) SetSpaceSettings(ctx context.Context, spaceID string, controls SpaceConversationControls) error {
	return s.moderate(ctx, spaceID, func(id string) (map[string]any, error) {
		return s.Chatman.SetSpaceSettings(ctx, id, controls, nil, nil)
	})
}

// AddAdmin promotes a participant to co-host.
func (s *Spaces) AddAdmin(ctx context.Context, spaceID, userID string) error {
	return s.moderate(ctx, spaceID, func(id string) (map[string]any, error) {
		return s.Chatman.AddAdmin(ctx, id, userID)
	})
}

// RemoveAdmin demotes a co-host back to a regular participant.
// hostSessionUUID is the host's own chatman session, as returned by
// Proxsee.ReconnectHost; "" falls back on the one recorded for the Space by
// SetHostSession (the voice package's Host records it).
func (s *Spaces) RemoveAdmin(ctx context.Context, spaceID, userID, hostSessionUUID string) error {
	return s.moderate(ctx, spaceID, func(id string) (map[string]any, error) {
		if hostSessionUUID == "" {
			hostSessionUUID = s.HostSession(id)
		}
		return s.Chatman.RemoveAdmin(ctx, id, hostSessionUUID, userID)
	})
}

// SetHostSession records the host's chatman session of a broadcast.
func (s *Spaces) SetHostSession(broadcastID, sessionUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hostSessions == nil {
		s.hostSessions = map[string]string{}
	}
	s.hostSessions[broadcastID] = sessionUUID
}

// HostSession is the host's chatman session recorded for a broadcast, or "".
func (s *Spaces) HostSession(broadcastID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostSessions[broadcastID]
}

// Client is the client the Spaces value works for.
func (s *Spaces) Client() *twitg0.Client { return s.c }

// MuteSpeaker mutes the speaker behind a session.
func (s *Spaces) MuteSpeaker(ctx context.Context, spaceID, sessionUUID string) error {
	_, err := s.Chatman.MuteSpeaker(ctx, sessionUUID, spacesExtractID(spaceID))
	return err
}

// UnmuteSpeaker unmutes the speaker behind a session. X refuses it (403)
// from the host: speakers turn their own microphone back on.
func (s *Spaces) UnmuteSpeaker(ctx context.Context, spaceID, sessionUUID string) error {
	_, err := s.Chatman.UnmuteSpeaker(ctx, sessionUUID, spacesExtractID(spaceID))
	return err
}

// Approve approves the speaker request of a session. With a spaceID the
// chat token of that Space is resolved first; with "" chatman must already
// be pointed at the Space, e.g. by GetCallStatus.
func (s *Spaces) Approve(ctx context.Context, sessionUUID, spaceID string) error {
	if spaceID != "" {
		if _, err := s.chatmanFor(ctx, spaceID); err != nil {
			return err
		}
	}
	_, err := s.Chatman.ApproveRequest(ctx, sessionUUID)
	return err
}

// Reject rejects the speaker request of a session; spaceID as in Approve.
func (s *Spaces) Reject(ctx context.Context, sessionUUID, spaceID string) error {
	if spaceID != "" {
		if _, err := s.chatmanFor(ctx, spaceID); err != nil {
			return err
		}
	}
	_, err := s.Chatman.RejectRequest(ctx, sessionUUID)
	return err
}

// RemoveParticipant removes accounts from a Space.
func (s *Spaces) RemoveParticipant(ctx context.Context, spaceID string, userIDs []string) error {
	_, err := s.Chatman.RemoveParticipant(ctx, spacesExtractID(spaceID), userIDs)
	return err
}

// RaiseHand sends the raised-hand reaction of an active speaker session.
// Listener sessions get a 403: to ask for the microphone use
// RequestToSpeak.
func (s *Spaces) RaiseHand(ctx context.Context, spaceID, sessionUUID string) error {
	_, err := s.Chatman.RaiseHand(ctx, sessionUUID, spacesExtractID(spaceID), "")
	return err
}

// LowerHand withdraws RaiseHand.
func (s *Spaces) LowerHand(ctx context.Context, spaceID, sessionUUID string) error {
	_, err := s.Chatman.LowerHand(ctx, sessionUUID, spacesExtractID(spaceID))
	return err
}

// --- sharing / subscriptions ---

// mutate posts a GraphQL mutation. As in twifork, only the HTTP status
// decides: a 200 answer whose body carries `errors` is a success.
func (s *Spaces) mutate(ctx context.Context, endpoint string, variables core.Vars) error {
	_, _, err := core.From(s.c).GQLPost(ctx, endpoint, variables, nil, nil)
	return err
}

// AddSharing shares a tweet into a Space. The id of the sharing shows up in
// Space.SharingIDs.
func (s *Spaces) AddSharing(ctx context.Context, spaceID, tweetID string) error {
	// The older {id, twitterUserIds} shape fails GraphQL validation.
	return s.mutate(ctx, api.GQLAudioSpaceAddSharing, core.Vars{
		"audio_space_id": spacesExtractID(spaceID),
		"sharing":        core.Vars{"shared_tweet": core.Vars{"tweet_id": tweetID}},
	})
}

// DeleteSharing removes a tweet shared into a Space. AudioSpaceById is
// eventually consistent and can still list the id for a few seconds.
func (s *Spaces) DeleteSharing(ctx context.Context, spaceID, sharingID string) error {
	return s.mutate(ctx, api.GQLAudioSpaceDeleteSharing, core.Vars{
		"audio_space_id": spacesExtractID(spaceID),
		"sharing_id":     sharingID,
	})
}

// SubscribeScheduled asks to be notified when a scheduled Space starts.
func (s *Spaces) SubscribeScheduled(ctx context.Context, spaceID string) error {
	return s.mutate(ctx, api.GQLSubscribeToScheduledSpace, core.Vars{"id": spacesExtractID(spaceID)})
}

// UnsubscribeScheduled undoes SubscribeScheduled.
func (s *Spaces) UnsubscribeScheduled(ctx context.Context, spaceID string) error {
	return s.mutate(ctx, api.GQLUnsubscribeFromScheduledSpace, core.Vars{"id": spacesExtractID(spaceID)})
}

// AssociateTweetWithBroadcast links a tweet to the broadcast of a Space.
func (s *Spaces) AssociateTweetWithBroadcast(ctx context.Context, spaceID, tweetID string, tweetExternal bool) error {
	_, err := s.Proxsee.AssociateTweetWithBroadcast(ctx, spacesExtractID(spaceID), tweetID, tweetExternal)
	return err
}
