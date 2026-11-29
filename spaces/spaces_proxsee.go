package spaces

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"sync"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Hosts and identifiers of the Periscope services behind Spaces, as found in
// the web bundle.
const (
	proxseeHost       = "https://proxsee-cf.pscp.tv"
	chatmanHost       = "https://guest-cf.pscp.tv"
	periscopeVendorID = "m5-proxsee-login-a2011357b73e"

	// proxsee answers 400 / 401 to requests that do not look like a browser.
	proxseeUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// spacesDefaultMetadata is the web client's createBroadcast payload for a new
// Space. Never mutated: callers overlay it with merge.
var spacesDefaultMetadata = core.Vars{
	"app_component":                   "audio-room",
	"content_type":                    "visual_audio",
	"conversation_controls":           0,
	"description":                     "",
	"height":                          1080,
	"is_360":                          false,
	"is_space_available_for_clipping": false,
	"is_space_available_for_replay":   false,
	"is_webrtc":                       true,
	"languages":                       []any{},
	"narrow_cast_space_type":          0, // 0 = all, 1 = employees, 2 = subscribers
	"region":                          "us-west-1",
	"replaykit_app_bundle":            "",
	"replaykit_app_name":              "",
	"requires_psp_version":            []any{},
	"scheduled_start_time":            0,
	"source":                          "",
	"ticket_group_id":                 "",
	"tickets_total":                   0,
	"topics":                          []any{},
	"width":                           1920,
}

// spacesDefaultPublish is the base payload proxsee expects on
// publishBroadcast.
var spacesDefaultPublish = core.Vars{
	"accept_guests":         true,
	"bit_rate":              0,
	"camera_rotation":       0,
	"has_location":          false,
	"invitees_twitter":      []any{},
	"locale":                "en-us",
	"lock":                  []any{},
	"lock_private_channels": []any{},
	"topics":                []any{},
	"lat":                   0,
	"lng":                   0,
	"friend_chat":           false,
	"private_chat":          false,
	"enable_sparkles":       false,
	"hidden":                false,
}

const spacesAlnum = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// spacesIdempotenceKey is the random X-Idempotence value the web client
// sends with every proxsee call.
func spacesIdempotenceKey() string {
	b := make([]byte, 64)
	for i := range b {
		b[i] = spacesAlnum[rand.IntN(len(spacesAlnum))]
	}
	return string(b)
}

// spacesBrief renders a payload for an error message.
func spacesBrief(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return core.Truncate(string(b), 300)
}

// spacesPostJSON posts a JSON body to a Periscope host (proxsee, chatman or a
// chat endpoint) and decodes the JSON object it answers with. It goes through
// the raw transport: those hosts take no X cookies and no transaction id.
// Any HTTP status >= 400 or non-JSON body is an ErrSpace.
func spacesPostJSON(ctx context.Context, c *twitg0.Client, rawURL string, header http.Header, body core.Vars) (map[string]any, error) {
	if body == nil {
		body = core.Vars{}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if header == nil {
		header = http.Header{}
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	resp, err := core.From(c).Send(ctx, http.MethodPost, rawURL, header, payload, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		e := core.NewErr(ErrSpace, "%s returned HTTP %d: %s", rawURL, resp.StatusCode, core.Truncate(string(resp.Body), 300))
		e.StatusCode, e.Header = resp.StatusCode, resp.Header
		return nil, e
	}
	data, err := jsonx.Decode(resp.Body)
	if err != nil {
		e := core.NewErr(ErrSpace, "%s returned a non-JSON body: %s", rawURL, core.Truncate(string(resp.Body), 300))
		e.StatusCode, e.Header = resp.StatusCode, resp.Header
		return nil, e
	}
	if m, ok := data.(map[string]any); ok {
		return m, nil
	}
	// `null` or a list: nothing a caller can read fields from.
	return map[string]any{}, nil
}

// ProxseeAPI is a client for the Periscope (proxsee) v2 API, which runs the
// broadcast lifecycle of a Space and hands out chat and service tokens.
//
// Authentication is two-step: the AuthenticatePeriscope GraphQL query gives a
// JWT, and loginTwitterToken exchanges it for a proxsee session cookie that
// every later call carries in its body. The login happens on first use.
//
// Every method returns the decoded response object as is.
type ProxseeAPI struct {
	c *twitg0.Client

	mu    sync.Mutex
	token string
	user  map[string]any
}

// headers are the browser-like headers proxsee requires on every call, not
// only the login one (plain headers get 400 / 401 on turnServers and others).
func (p *ProxseeAPI) headers() http.Header {
	h := http.Header{}
	h.Set("X-Periscope-User-Agent", "Twitter/m5")
	h.Set("X-Attempt", "1")
	h.Set("X-Idempotence", spacesIdempotenceKey())
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", proxseeUserAgent)
	h.Set("Referer", "https://x.com/")
	h.Set("sec-ch-ua", `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`)
	h.Set("sec-ch-ua-platform", `"Windows"`)
	h.Set("sec-ch-ua-mobile", "?0")
	return h
}

// Login exchanges an AuthenticatePeriscope JWT for a proxsee session. It is
// a no-op once logged in, and every other method calls it on demand, so an
// explicit call is only needed to pass createUser: true, which lets proxsee
// create the Periscope user of an account that never used Spaces.
func (p *ProxseeAPI) Login(ctx context.Context, createUser bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" {
		return nil
	}
	resp, _, err := core.From(p.c).GQLGet(ctx, api.GQLAuthenticatePeriscope, core.Vars{}, nil, nil)
	if err != nil {
		return err
	}
	// The JWT normally sits directly under the snake_case field.
	jwt := jsonx.Str(resp, "data", "authenticate_periscope")
	if jwt == "" {
		jwt = jsonx.Str(resp, "data", "authenticate_periscope", "token")
	}
	if jwt == "" {
		return core.NewErr(ErrProxseeAuth, "authenticatePeriscope returned no token: %s", spacesBrief(jsonx.Dig(resp, "data")))
	}
	// The bare path (no `twitter/` prefix) is what proxsee expects. Do not
	// send `direct`: the web bundle still carries it, but its presence makes
	// proxsee answer 400.
	login, err := spacesPostJSON(ctx, p.c, proxseeHost+"/api/v2/loginTwitterToken", p.headers(), core.Vars{
		"jwt":         jwt,
		"vendor_id":   periscopeVendorID,
		"create_user": createUser,
	})
	if err != nil {
		if apiErr, ok := err.(*twitg0.APIError); ok && apiErr.Kind == ErrSpace {
			apiErr.Kind = ErrProxseeAuth
		}
		return err
	}
	cookie := jsonx.Str(login, "cookie")
	if cookie == "" {
		return core.NewErr(ErrProxseeAuth, "loginTwitterToken returned no cookie: %s", spacesBrief(login))
	}
	p.token = cookie
	p.user = jsonx.Map(login, "user")
	return nil
}

// Post calls a proxsee v2 endpoint with the session cookie added to payload,
// logging in first when needed. It is the escape hatch for endpoints this
// type has no method for.
func (p *ProxseeAPI) Post(ctx context.Context, endpoint string, payload map[string]any) (map[string]any, error) {
	if err := p.Login(ctx, false); err != nil {
		return nil, err
	}
	p.mu.Lock()
	token := p.token
	p.mu.Unlock()
	// Every endpoint lives under the bare /api/v2/ prefix. The web bundle
	// derives a `twitter/` prefix from the login's user type, but current
	// logins carry no type and the prefixed paths answer 404 / 401.
	return spacesPostJSON(ctx, p.c, proxseeHost+"/api/v2/"+endpoint, p.headers(), core.Merge(payload, core.Vars{"cookie": token}))
}

func (p *ProxseeAPI) userField(key string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return jsonx.Str(p.user, key)
}

// PeriscopeUserID is the Periscope id of the logged-in account, "" before
// the login.
func (p *ProxseeAPI) PeriscopeUserID() string { return p.userField("id") }

// TwitterScreenName is the screen name proxsee knows the account by.
func (p *ProxseeAPI) TwitterScreenName() string { return p.userField("twitter_screen_name") }

// TwitterID is the X user id proxsee knows the account by.
func (p *ProxseeAPI) TwitterID() string { return p.userField("twitter_id") }

// DisplayName is the account's display name on Periscope.
func (p *ProxseeAPI) DisplayName() string { return p.userField("display_name") }

// --- broadcast lifecycle ---

// CreateBroadcast creates a broadcast from metadata (see
// Spaces.CreateSpace for the Space defaults). The response holds broadcast,
// access_token, room_id, stream_name, credential, webrtc_gw_url and more.
func (p *ProxseeAPI) CreateBroadcast(ctx context.Context, metadata map[string]any) (map[string]any, error) {
	return p.Post(ctx, "createBroadcast", metadata)
}

// PublishBroadcast publishes a created broadcast. extra is laid over the
// default publish payload and must name the broadcast and its Janus room.
func (p *ProxseeAPI) PublishBroadcast(ctx context.Context, extra map[string]any) (map[string]any, error) {
	return p.Post(ctx, "publishBroadcast", core.Merge(spacesDefaultPublish, extra))
}

// EndBroadcast tears a broadcast down.
func (p *ProxseeAPI) EndBroadcast(ctx context.Context, broadcastID string) (map[string]any, error) {
	return p.Post(ctx, "endBroadcast", core.Vars{"broadcast_id": broadcastID})
}

// PrePublishScheduledAudioBroadcast prepares a scheduled Space for going
// live.
func (p *ProxseeAPI) PrePublishScheduledAudioBroadcast(ctx context.Context, broadcastID string) (map[string]any, error) {
	return p.Post(ctx, "prePublishScheduledAudioBroadcast", core.Vars{"broadcast_id": broadcastID})
}

// CancelScheduledSpace cancels a scheduled Space.
func (p *ProxseeAPI) CancelScheduledSpace(ctx context.Context, broadcastID string) (map[string]any, error) {
	return p.Post(ctx, "cancelScheduledAudioBroadcast", core.Vars{"broadcast_id": broadcastID})
}

// GetScheduledSpaces lists the account's scheduled Spaces.
func (p *ProxseeAPI) GetScheduledSpaces(ctx context.Context) (map[string]any, error) {
	return p.Post(ctx, "getScheduledAudioBroadcasts", nil)
}

// ReconnectHost gives the host of a broadcast a fresh session: the host's
// chatman session_uuid plus new Janus credentials.
func (p *ProxseeAPI) ReconnectHost(ctx context.Context, broadcastID string) (map[string]any, error) {
	return p.Post(ctx, "reconnectHost", core.Vars{"broadcast_id": broadcastID})
}

// AssociateTweetWithBroadcast links a tweet to a broadcast.
func (p *ProxseeAPI) AssociateTweetWithBroadcast(ctx context.Context, broadcastID, tweetID string, tweetExternal bool) (map[string]any, error) {
	return p.Post(ctx, "associateTweetWithBroadcast", core.Vars{
		"broadcast_id":   broadcastID,
		"tweet_id":       tweetID,
		"tweet_external": tweetExternal,
	})
}

// --- chat / media ---

// AccessChat exchanges a chat token for {endpoint, room_id, access_token}.
func (p *ProxseeAPI) AccessChat(ctx context.Context, chatToken string) (map[string]any, error) {
	return p.Post(ctx, "accessChat", core.Vars{"chat_token": chatToken})
}

// AccessChatPublic is AccessChat for non-participants; the access it grants
// is read-only.
func (p *ProxseeAPI) AccessChatPublic(ctx context.Context, chatToken string) (map[string]any, error) {
	return p.Post(ctx, "accessChatPublic", core.Vars{"chat_token": chatToken})
}

// ChatHistoryOptions are the optional parameters of GetChatHistory. The zero
// value asks for the 1000 most recent messages.
type ChatHistoryOptions struct {
	Cursor string // "" for the first page
	Limit  int    // 1000 when <= 0
	Since  any    // sent as is; nil when unset
	// NoQuickGet turns off the quick_get flag the web client always sets.
	NoQuickGet bool
}

// GetChatHistory reads a page of chat history from the chat endpoint and
// with the access token AccessChat returned. The response holds `messages`
// and the `cursor` of the next page.
func (p *ProxseeAPI) GetChatHistory(ctx context.Context, endpoint, accessToken string, opts *ChatHistoryOptions) (map[string]any, error) {
	if opts == nil {
		opts = &ChatHistoryOptions{}
	}
	payload := core.Vars{
		"access_token": accessToken,
		"cursor":       nil,
		"limit":        1000,
		"since":        opts.Since,
		"quick_get":    !opts.NoQuickGet,
	}
	if opts.Cursor != "" {
		payload["cursor"] = opts.Cursor
	}
	if opts.Limit > 0 {
		payload["limit"] = opts.Limit
	}
	// The chat endpoint is its own host and takes neither the proxsee
	// cookie nor its headers.
	return spacesPostJSON(ctx, p.c, endpoint+"/chatapi/v1/history", nil, payload)
}

// GetTurnServers returns the TURN servers for WebRTC: {uris, username,
// password}.
func (p *ProxseeAPI) GetTurnServers(ctx context.Context) (map[string]any, error) {
	return p.Post(ctx, "turnServers", nil)
}

// GetTokenForService returns an authorization token for another Periscope
// service, e.g. "guest" for chatman.
func (p *ProxseeAPI) GetTokenForService(ctx context.Context, service string) (map[string]any, error) {
	return p.Post(ctx, "authorizeToken", core.Vars{"service": service})
}

// WebRTCBroadcastMeta posts publisher-side WebRTC metadata.
func (p *ProxseeAPI) WebRTCBroadcastMeta(ctx context.Context, payload map[string]any) (map[string]any, error) {
	return p.Post(ctx, "webrtcBroadcastMeta", payload)
}

// WebRTCPlaybackMeta posts listener-side WebRTC metadata.
func (p *ProxseeAPI) WebRTCPlaybackMeta(ctx context.Context, payload map[string]any) (map[string]any, error) {
	return p.Post(ctx, "webrtcPlaybackMeta", payload)
}
