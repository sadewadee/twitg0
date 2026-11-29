package spaces

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const (
	spacesTestID    = "1DXGydznBYWKM"
	spacesTestSpace = `{"data":{"audioSpace":{
 "metadata":{"rest_id":"1DXGydznBYWKM","state":"Running","title":"Go time","media_key":"28_99",
  "created_at":1700000000000,"started_at":"1700000001000","scheduled_start":1700000002000,
  "is_space_available_for_replay":true,"creator_results":{"result":{"rest_id":"42"}}},
 "participants":{"speakers":[{"user_results":{"result":{"rest_id":"7"}}},{"user_results":{"rest_id":"8"}},{"user_results":{}},"junk"]},
 "chat":{"chat_token":"EMBEDDED"},
 "sharings":{"items":[{"sharing_id":"sh1"},{}]}}}}`
	spacesTestStream = `{"session_id":"sess","chatToken":"RAWCHAT",
 "source":{"location":"https://loc/a.m3u8","noRedirectPlaybackUrl":"https://nr/a.m3u8","stream_type":"hls"}}`
	spacesTestAccess = `{"endpoint":"https://chat.example","room_id":"room1","access_token":"CHATACCESS","read_only":true}`
)

// spacesFake wires a running Space and the Periscope services into fx.
func spacesFake(t *testing.T) (*twitg0.Client, *fakex.X) {
	t.Helper()
	c, fx := fakex.NewClient(t)
	spacesFakePeriscope(fx)
	fx.On("AudioSpaceById", spacesTestSpace)
	fx.On("live_video_stream/status/28_99", spacesTestStream)
	fx.On("/api/v2/accessChat", spacesTestAccess)
	return c, fx
}

func TestSpacesExtractID(t *testing.T) {
	for in, want := range map[string]string{
		"1DXGydznBYWKM": "1DXGydznBYWKM",
		"  https://x.com/i/spaces/1DXGydznBYWKM/ ":      "1DXGydznBYWKM",
		"https://x.com/i/spaces/1DXGydznBYWKM?s=20":     "1DXGydznBYWKM",
		"https://x.com/i/spaces/1DXGydznBYWKM/peek#top": "1DXGydznBYWKM",
		"": "",
	} {
		if got := spacesExtractID(in); got != want {
			t.Errorf("spacesExtractID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetSpace(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)

	sp, err := s.GetSpace(ctx, "https://x.com/i/spaces/"+spacesTestID+"?s=20")
	if err != nil {
		t.Fatal(err)
	}
	want := &Space{
		ID: spacesTestID, State: SpaceStateRunning, Title: "Go time", MediaKey: "28_99", IsAvailableForReplay: true,
		CreatedAt: 1700000000000, StartedAt: 1700000001000, ScheduledStart: 1700000002000,
		HostUserID: "42", SpeakerIDs: []string{"7", "8"}, SharingIDs: []string{"sh1"}, ChatToken: "EMBEDDED", Raw: sp.Raw,
		// The parts are views of Raw.
		Metadata: sp.Raw["metadata"].(map[string]any), Participants: sp.Participants, Host: sp.Host, Chat: sp.Chat,
		Tweet: sp.Tweet, Broadcast: sp.Broadcast, Sharings: sp.Sharings,
	}
	if len(sp.Participants) == 0 || len(sp.Sharings) != 2 { // the raw items, the empty one included
		t.Errorf("parts not filled: participants %v, sharings %v", sp.Participants, sp.Sharings)
	}
	if !reflect.DeepEqual(sp, want) {
		t.Fatalf("bad space:\n got %+v\nwant %+v", sp, want)
	}
	if !sp.IsLive() || sp.IsScheduled() || len(sp.Raw) == 0 || !strings.Contains(sp.String(), spacesTestID) {
		t.Errorf("bad helpers on %v", sp)
	}
	call := fx.Last("AudioSpaceById")
	spacesSameJSON(t, "variables", call.Query["variables"], `{"id":"1DXGydznBYWKM","isMetatagsQuery":false,"withReplays":true,
		"withListeners":true,"withSuperFollowsUserFields":true,"withSuperFollowsTweetFields":true,"withBirdwatchPivots":false,
		"withDownvotePerspective":false,"withReactionsMetadata":false,"withReactionsPerspective":false,"withScheduledSpaces":true}`)
	if !strings.Contains(call.Query["features"], `"spaces_2022_h2_clipping":true`) {
		t.Errorf("features = %s", call.Query["features"])
	}

	if _, err = s.GetSpaceWith(ctx, spacesTestID, false, false); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("AudioSpaceById").Query["variables"]; !strings.Contains(v, `"withReplays":false`) || !strings.Contains(v, `"withListeners":false`) {
		t.Errorf("variables = %s", v)
	}

	// The `host` object wins over the creator when X sends one.
	fx.On("AudioSpaceById", `{"data":{"audioSpace":{"metadata":{"rest_id":"x","state":"Scheduled"},"host":{"rest_id":"9"}}}}`)
	if sp, err = s.GetSpace(ctx, "x"); err != nil || sp.HostUserID != "9" || !sp.IsScheduled() || sp.SpeakerIDs != nil {
		t.Fatalf("bad space %+v, %v", sp, err)
	}
}

func TestGetSpaceNotFound(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	s := New(c)
	for _, body := range []string{`{"data":{}}`, `{"data":{"audioSpace":null}}`, `"not an object"`} {
		fx.On("AudioSpaceById", body)
		if sp, err := s.GetSpace(ctx, "nope"); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "not found: nope") {
			t.Errorf("%s: want a not-found ErrSpace, got %v, %v", body, sp, err)
		}
	}
	// Errors in a 200 body are not raised: the missing audioSpace decides.
	fx.On("AudioSpaceById", `{"errors":[{"message":"Bad id","code":214}],"data":{}}`)
	if _, err := s.GetSpace(ctx, "nope"); !errors.Is(err, ErrSpace) || !strings.Contains(err.Error(), "not found: nope") {
		t.Errorf("want the not-found ErrSpace, got %v", err)
	}
	// An empty audioSpace is an empty Space, as in twifork.
	fx.On("AudioSpaceById", `{"data":{"audioSpace":{}}}`)
	if sp, err := s.GetSpace(ctx, "nope"); err != nil || sp == nil || sp.ID != "" {
		t.Errorf("want an empty Space, got %+v, %v", sp, err)
	}
	// The id is not checked: an empty one goes out as it is.
	if _, err := s.GetSpace(ctx, " / "); err != nil {
		t.Errorf("an empty id is sent as it is, got %v", err)
	}
}

const spacesTestSearch = `{"data":{"search_by_raw_query":{"audio_spaces_grouped_by_section":{"sections":[
 {"items":[{"kind":"Audiospace","space":{"rest_id":"A1"}},{"space":{"metadata":{"rest_id":"B2","title":"inline"}}},{"other":1}]},
 {"items":[{"space":{"rest_id":"C3"}}]}]}}}}`

func TestSpacesSearch(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	s := New(c)
	fx.On("AudioSpaceSearch", spacesTestSearch)

	found, err := s.Search(ctx, "music", &SearchOptions{IDsOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 || found[0].ID != "A1" || found[1].ID != "B2" || found[1].Title != "inline" || found[2].ID != "C3" {
		t.Fatalf("bad results: %v", found)
	}
	call := fx.Last("AudioSpaceSearch")
	if call.Method != "POST" {
		t.Errorf("the search must be a POST, was %s", call.Method)
	}
	spacesSameJSON(t, "search", call.Body, `{"variables":{"filter":"Live","query":"music"},"queryId":"NTq79TuSz6fHj8lQaferJw"}`)
	if len(fx.Calls()) != 1 {
		t.Errorf("an id-only search made %d requests", len(fx.Calls()))
	}

	// Hydration resolves every id; a Space that vanished keeps its id.
	fx.OnFunc("AudioSpaceById", func(call fakex.Call) (int, string) {
		for _, id := range []string{"A1", "C3"} {
			if strings.Contains(call.Query["variables"], `"id":"`+id+`"`) {
				return 200, `{"data":{"audioSpace":{"metadata":{"rest_id":"` + id + `","title":"full ` + id + `","state":"Running"}}}}`
			}
		}
		return 404, `{}`
	})
	found, err = s.Search(ctx, "music", &SearchOptions{Filter: SpaceSearchUpcoming})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 || found[0].Title != "full A1" || found[1].ID != "B2" || found[1].Title != "inline" || !found[2].IsLive() {
		t.Fatalf("bad hydrated results: %v", found)
	}
	if !strings.Contains(fx.Last("AudioSpaceSearch").Body, `"filter":"Upcoming"`) || fx.Count("AudioSpaceById") != 3 {
		t.Errorf("filter or hydration requests off: %d lookups", fx.Count("AudioSpaceById"))
	}

	fx.On("AudioSpaceSearch", `{"data":{"search_by_raw_query":null}}`)
	if found, err = s.Search(ctx, "x", &SearchOptions{Filter: SpaceSearchTop}); err != nil || len(found) != 0 {
		t.Fatalf("want no results, got %v, %v", found, err)
	}
	// A 200 answer without results is an empty list, errors or not.
	fx.On("AudioSpaceSearch", `{"errors":[{"message":"boom"}]}`)
	if found, err = s.Search(ctx, "x", &SearchOptions{Filter: SpaceSearchTop}); err != nil || len(found) != 0 {
		t.Fatalf("want no results, got %v, %v", found, err)
	}
}

func TestSpacesTopics(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("BrowseSpaceTopics", `{"data":{"browse_space_topics":{"categories":[{"name":"Music","topics":[{"topic_id":"1"}]},"junk",{"name":"Tech"}]}}}`)
	topics, err := New(c).Topics(context.Background())
	if err != nil || len(topics) != 2 || jsonx.Str(topics[0], "topics", 0, "topic_id") != "1" || topics[1]["name"] != "Tech" {
		t.Fatal(topics, err)
	}
	if v := fx.Last("BrowseSpaceTopics").Query["variables"]; v != "{}" {
		t.Errorf("variables = %q", v)
	}
}

func TestSpacesStream(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)

	st, err := s.GetStream(ctx, "28_99")
	if err != nil {
		t.Fatal(err)
	}
	if st.SessionID != "sess" || st.ChatToken != "RAWCHAT" || st.StreamType != "hls" || st.SourceLocation != "https://loc/a.m3u8" ||
		st.HLSURL() != "https://nr/a.m3u8" || len(st.Raw) == 0 {
		t.Fatalf("bad stream: %+v", st)
	}
	call := fx.Last("live_video_stream/status")
	if !strings.HasPrefix(call.URL, "https://x.com/i/api/1.1/live_video_stream/status/28_99?") ||
		call.Query["client"] != "web" || call.Query["use_syndication_guest_id"] != "false" || call.Query["cookie_set_host"] != "x.com" {
		t.Errorf("bad request: %s", call.URL)
	}

	sp, _ := s.GetSpace(ctx, spacesTestID)
	if u, err := s.StreamURL(ctx, sp); err != nil || u != "https://nr/a.m3u8" {
		t.Fatal(u, err)
	}
	// Without a no-redirect URL the source location is the one to play.
	fx.On("live_video_stream/status", `{"source":{"location":"https://loc/a.m3u8"}}`)
	if u, err := s.StreamURL(ctx, sp); err != nil || u != "https://loc/a.m3u8" {
		t.Fatal(u, err)
	}
	fx.On("live_video_stream/status", `<html>just a moment</html>`)
	if _, err := s.StreamURL(ctx, sp); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace for a body that is no stream, got %v", err)
	}
	n := len(fx.Calls())
	if u, err := s.StreamURL(ctx, &Space{ID: "x"}); err != nil || u != "" || len(fx.Calls()) != n {
		t.Fatalf("a Space without media key has no stream: %q, %v", u, err)
	}
	fx.OnStatus("live_video_stream/status", 404, `{}`)
	if _, err := s.StreamURL(ctx, sp); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound for an ended Space, got %v", err)
	}
}

func TestNewChatMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  string
		want ChatMessage
	}{
		"chat message": {
			`{"kind":1,"payload":"{\"room\":\"r\",\"body\":\"{\\\"body\\\":\\\"hello\\\",\\\"type\\\":1,\\\"session_uuid\\\":\\\"su\\\"}\",\"sender\":{\"user_id\":\"1p\"},\"timestamp\":1700000000123}"}`,
			ChatMessage{Type: "message", Sender: map[string]any{"user_id": "1p"}, Body: "hello", Timestamp: 1700000000123, SessionUUID: "su", Kind: "1"},
		},
		"control event": {
			`{"kind":2,"timestamp":5,"sender":{"user_id":"raw"},"payload":"{\"body\":\"{\\\"guestParticipantIndex\\\":3}\",\"session_uuid\":\"ps\"}"}`,
			ChatMessage{Type: "message", Sender: map[string]any{"user_id": "raw"}, Timestamp: 5, SessionUUID: "ps", Kind: "event"},
		},
		"typed event keeps its type": {
			`{"payload":"{\"type\":\"presence\",\"body\":\"{\\\"type\\\":40}\"}"}`,
			ChatMessage{Type: "presence", Kind: "40"},
		},
		"text field, default kind": {
			`{"payload":"{\"body\":\"{\\\"text\\\":\\\"hi\\\",\\\"type\\\":0}\"}"}`,
			ChatMessage{Type: "message", Body: "hi", Kind: "text"},
		},
		"plain string body": {
			`{"type":"chat","payload":"{\"body\":\"just text\"}"}`,
			ChatMessage{Type: "chat", Body: "just text", Kind: "text"},
		},
		"object payload and body": {
			`{"payload":{"body":{"message":"m","kind":"note"},"timestamp":"7"}}`,
			ChatMessage{Type: "message", Body: "m", Timestamp: 7, Kind: "note"},
		},
		"broken payload": {`{"payload":"{not json"}`, ChatMessage{Type: "message"}},
		"no payload":     {`{}`, ChatMessage{Type: "message"}},
	} {
		v, err := jsonx.Decode([]byte(tc.raw))
		if err != nil {
			t.Fatalf("%s: bad fixture: %v", name, err)
		}
		got := newChatMessage(jsonx.Map(v))
		tc.want.Raw = got.Raw
		if got.Sender == nil {
			got.Sender = tc.want.Sender
		}
		if !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, *got, tc.want)
		}
	}
}

func TestSpacesChat(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	sp, err := s.GetSpace(ctx, spacesTestID)
	if err != nil {
		t.Fatal(err)
	}

	chat, err := s.Chat(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	if chat.ChatToken != "RAWCHAT" || chat.Endpoint != "https://chat.example" || chat.RoomID != "room1" || chat.AccessToken != "CHATACCESS" || !chat.ReadOnly {
		t.Fatalf("bad chat: %+v", chat)
	}
	spacesSameJSON(t, "accessChat", fx.Last("/api/v2/accessChat").Body, `{"chat_token":"RAWCHAT","cookie":"PCOOKIE"}`)
	if strings.Contains(fx.Last("/api/v2/accessChat").URL, "Public") {
		t.Error("accessChatPublic only grants read-only access")
	}

	fx.OnFunc("chat.example/chatapi/v1/history", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Body, `"cursor":"c2"`) {
			return 200, `{"messages":[{"payload":"{\"body\":\"third\"}"}],"cursor":""}`
		}
		return 200, `{"messages":[{"payload":"{\"body\":\"first\"}"},"junk",{"payload":"{\"body\":\"second\"}"}],"cursor":"c2"}`
	})
	page, err := chat.History(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].Body != "first" || page.Items[1].Body != "second" || page.NextCursor != "c2" {
		t.Fatalf("bad page: %+v", page)
	}
	spacesSameJSON(t, "history", fx.Last("chatapi/v1/history").Body,
		`{"access_token":"CHATACCESS","cursor":null,"limit":1000,"since":null,"quick_get":true}`)
	if page, err = page.Next(ctx); err != nil || len(page.Items) != 1 || page.Items[0].Body != "third" || page.NextCursor != "" {
		t.Fatalf("bad second page: %+v, %v", page, err)
	}
	if _, err = chat.History(ctx, "c9", 5); err != nil || !strings.Contains(fx.Last("chatapi/v1/history").Body, `"limit":5`) {
		t.Fatal(err)
	}
	if _, err = (&SpaceChat{}).History(ctx, "", 0); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace for an unresolved chat, got %v", err)
	}

	// An ended Space has no stream status any more: the token embedded
	// in the Space payload takes over.
	fx.OnStatus("live_video_stream/status", 404, `{}`)
	if chat, err = s.Chat(ctx, sp); err != nil || chat.ChatToken != "EMBEDDED" {
		t.Fatalf("bad fallback: %+v, %v", chat, err)
	}
	spacesSameJSON(t, "accessChat", fx.Last("/api/v2/accessChat").Body, `{"chat_token":"EMBEDDED","cookie":"PCOOKIE"}`)

	// No token anywhere: a failing stream lookup is ignored, as in twifork,
	// so the error is the missing token.
	if _, err = s.Chat(ctx, &Space{ID: "x", MediaKey: "28_99"}); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
	if _, err = s.Chat(ctx, &Space{ID: "x"}); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
	if _, err = s.Chat(ctx, nil); err == nil {
		t.Fatal("a nil Space must be refused")
	}
}

func TestCreateSpace(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	fx.On("/api/v2/createBroadcast", `{"broadcast":{"id":"b1","twitter_id":42},"access_token":"HOSTACCESS","room_id":"room",
		"stream_name":"stream","credential":"cred","webrtc_gw_url":"https://gw.example/janus"}`)

	created, err := s.CreateSpace(ctx, "hello", SpaceSpeakersEveryone, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &CreatedSpace{BroadcastID: "b1", AccessToken: "HOSTACCESS", Credential: "cred", WebRTCGatewayURL: "https://gw.example/janus",
		StreamName: "stream", RoomID: "room", HostTwitterID: "42", Raw: created.Raw}
	if !reflect.DeepEqual(created, want) {
		t.Fatalf("bad result:\n got %+v\nwant %+v", created, want)
	}
	// Creating may have to create the Periscope user of the account.
	if !strings.Contains(fx.Last("loginTwitterToken").Body, `"create_user":true`) {
		t.Errorf("login body = %s", fx.Last("loginTwitterToken").Body)
	}
	spacesSameJSON(t, "createBroadcast", fx.Last("createBroadcast").Body, `{"cookie":"PCOOKIE","title":"hello","description":"",
		"app_component":"audio-room","content_type":"visual_audio","conversation_controls":2,"height":1080,"is_360":false,
		"is_space_available_for_clipping":false,"is_space_available_for_replay":false,"is_webrtc":true,"languages":[],
		"narrow_cast_space_type":0,"region":"us-west-1","replaykit_app_bundle":"","replaykit_app_name":"","requires_psp_version":[],
		"scheduled_start_time":0,"source":"","ticket_group_id":"","tickets_total":0,"topics":[],"width":1920}`)
	// Nothing is published: that takes a Janus room.
	if fx.Count("publishBroadcast") != 0 || fx.Count("guest-cf.pscp.tv") != 0 {
		t.Error("CreateSpace must stop at createBroadcast")
	}

	fx.On("/api/v2/createBroadcast", `{"broadcast_id":"b2"}`)
	created, err = s.CreateSpace(ctx, "later", SpaceSpeakersByApproval, &CreateSpaceOptions{
		Description: "d", Topics: []any{"t"}, NarrowCastSpaceType: 2, AvailableForReplay: true, AvailableForClipping: true,
		ScheduledStart: time.UnixMilli(1893456000123), Languages: []string{"ja"}, Region: "eu-west-1",
		ExtraMetadata: map[string]any{"width": 1, "extra": "x"},
	})
	if err != nil || created.BroadcastID != "b2" {
		t.Fatal(created, err)
	}
	body, _ := spacesTake(t, fx.Last("createBroadcast").Body, "cookie", "app_component", "content_type", "height", "is_360", "is_webrtc",
		"replaykit_app_bundle", "replaykit_app_name", "requires_psp_version", "source", "ticket_group_id", "tickets_total")
	spacesSameJSON(t, "scheduled createBroadcast", body, `{"title":"later","description":"d","topics":["t"],"conversation_controls":0,
		"narrow_cast_space_type":2,"is_space_available_for_replay":true,"is_space_available_for_clipping":true,
		"scheduled_start_time":1893456000123,"languages":["ja"],"region":"eu-west-1","width":1,"extra":"x"}`)
	if spacesDefaultMetadata["width"] != 1920 || len(spacesDefaultMetadata) != 21 {
		t.Errorf("the default metadata was modified: %v", spacesDefaultMetadata)
	}
}

func TestPublishSpace(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	created := &CreatedSpace{BroadcastID: "b1", AccessToken: "HOSTACCESS", HostTwitterID: "42"}

	err := s.PublishSpace(ctx, created, PublishSpaceParams{
		Title: "hello", ConversationControls: SpaceSpeakersEveryone,
		WebRTCSessionID: 4503599627370497, WebRTCHandleID: 11, JanusPublisherID: 33,
		Extra: map[string]any{"locale": "ja-jp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "publishBroadcast", fx.Last("publishBroadcast").Body, `{"cookie":"PCOOKIE","broadcast_id":"b1","status":"hello",
		"topics":[],"conversation_controls":2,"mentioned_twitter_user_ids":[],"janus_publisher_id":33,"janus_room_id":"b1",
		"webrtc_handle_id":11,"webrtc_session_id":4503599627370497,"locale":"ja-jp",
		"accept_guests":true,"bit_rate":0,"camera_rotation":0,"has_location":false,"invitees_twitter":[],"lock":[],
		"lock_private_channels":[],"lat":0,"lng":0,"friend_chat":false,"private_chat":false,"enable_sparkles":false,"hidden":false}`)
	// The host is registered as admin with the host's own chat token.
	spacesSameJSON(t, "admin invite", fx.Last("audiospace/admin/invite").Body,
		`{"broadcast_id":"b1","twitter_user_ids":["42"],"session_uuid":"","chat_token":"HOSTACCESS"}`)

	// Chatman now carries the token of this Space: moderating it by
	// session needs no lookup.
	if err = s.MuteSpeaker(ctx, "b1", "s1"); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "muteSpeaker", spacesNoNTP(t, fx.Last("audiospace/muteSpeaker").Body),
		`{"session_uuid":"s1","broadcast_id":"b1","chat_token":"HOSTACCESS"}`)
	if n := fx.Count("AudioSpaceById"); n != 0 {
		t.Errorf("%d Space lookups", n)
	}

	// The admin registration is best effort; the host id falls back to
	// the one proxsee knows.
	fx.OnStatus("audiospace/admin/invite", 500, `nope`)
	created.HostTwitterID = ""
	if err = s.PublishSpace(ctx, created, PublishSpaceParams{}); err != nil {
		t.Fatalf("a refused admin invite must not fail the publish: %v", err)
	}
	if !strings.Contains(fx.Last("audiospace/admin/invite").Body, `"twitter_user_ids":["42"]`) {
		t.Errorf("invite body = %s", fx.Last("audiospace/admin/invite").Body)
	}

	fx.OnStatus("publishBroadcast", 500, `no janus room`)
	if err = s.PublishSpace(ctx, created, PublishSpaceParams{}); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
	if err = s.PublishSpace(ctx, &CreatedSpace{}, PublishSpaceParams{}); err == nil || errors.Is(err, ErrSpace) {
		t.Fatalf("want an argument error, got %v", err)
	}
}

// spacesNoNTP drops the NTP fields from a chatman body.
func spacesNoNTP(t *testing.T, body string) string {
	t.Helper()
	rest, _ := spacesTake(t, body, "ntpForBroadcasterFrame", "ntpForLiveFrame")
	return rest
}

// spacesFlaky fails the first requests to a URL at the transport level.
type spacesFlaky struct {
	*fakex.X
	match    string
	failures int
	attempts int
}

func (f *spacesFlaky) Do(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.String(), f.match) {
		f.attempts++
		if f.attempts <= f.failures {
			return nil, errors.New("connection reset by peer")
		}
	}
	return f.X.Do(req)
}

func TestEndSpace(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()

	if err := New(c).EndSpace(ctx, "https://x.com/i/spaces/"+spacesTestID); err != nil {
		t.Fatal(err)
	}
	// The chat side is closed with the stream's token, then the
	// broadcast is torn down.
	spacesSameJSON(t, "endAudiospace", fx.Last("audiospace/admin/endAudiospace").Body, `{"broadcast_id":"1DXGydznBYWKM","chat_token":"RAWCHAT"}`)
	spacesSameJSON(t, "endBroadcast", fx.Last("/api/v2/endBroadcast").Body, `{"broadcast_id":"1DXGydznBYWKM","cookie":"PCOOKIE"}`)
	if last := fx.Calls()[len(fx.Calls())-1]; !strings.Contains(last.URL, "endBroadcast") {
		t.Errorf("endBroadcast must come last, got %s", last.URL)
	}

	// Nothing on the chat side may get in the way of endBroadcast, and a
	// refusal of an already ended broadcast is not an error.
	fx.OnStatus("AudioSpaceById", 404, `{}`)
	fx.OnStatus("/api/v2/endBroadcast", 400, `{"msg":"already ended"}`)
	n := fx.Count("endBroadcast")
	if err := New(c).EndSpace(ctx, spacesTestID); err != nil {
		t.Fatal(err)
	}
	if fx.Count("endBroadcast") != n+1 {
		t.Error("endBroadcast was not sent")
	}
	if err := New(c).EndSpace(ctx, ""); err == nil {
		t.Error("an empty id must be refused")
	}

	// A failed Periscope login is swallowed like any SpaceError, as in twifork.
	fx.On("loginTwitterToken", `{}`)
	if err := spacesFresh(c).EndSpace(ctx, spacesTestID); err != nil {
		t.Fatalf("a failed login is no error, got %v", err)
	}
	// So is an X-side failure, without retries.
	fx.OnStatus("AuthenticatePeriscope", 401, `{}`)
	n = fx.Count("AuthenticatePeriscope")
	if err := spacesFresh(c).EndSpace(ctx, spacesTestID); !errors.Is(err, twitg0.ErrUnauthorized) || fx.Count("AuthenticatePeriscope") != n+1 {
		t.Fatalf("want one ErrUnauthorized, got %v after %d tries", err, fx.Count("AuthenticatePeriscope")-n)
	}
}

func TestEndSpaceRetriesTransportErrors(t *testing.T) {
	for _, tc := range []struct {
		failures, attempts int
		ok                 bool
	}{{2, 3, true}, {3, 3, false}} {
		fx := fakex.New(t)
		spacesFakePeriscope(fx)
		fx.OnStatus("AudioSpaceById", 404, `{}`)
		flaky := &spacesFlaky{X: fx, match: "endBroadcast", failures: tc.failures}
		c, err := twitg0.New(twitg0.WithHTTPClient(flaky))
		if err != nil {
			t.Fatal(err)
		}
		c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
		s := New(c)
		s.retryDelay = time.Millisecond
		err = s.EndSpace(context.Background(), spacesTestID)
		if (err == nil) != tc.ok || flaky.attempts != tc.attempts {
			t.Errorf("%d failures: err = %v after %d attempts", tc.failures, err, flaky.attempts)
		}
	}
}

func TestScheduledSpaces(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)

	fx.On("getScheduledAudioBroadcasts", `{"broadcasts":[{"broadcast":{"id":"b1","state":"NOT_STARTED"}},{"id":"b2"},"junk"]}`)
	list, err := s.GetScheduledSpaces(ctx)
	if err != nil || len(list) != 2 || list[0]["id"] != "b1" || list[0]["state"] != "NOT_STARTED" || list[1]["id"] != "b2" {
		t.Fatal(list, err)
	}
	if !strings.Contains(fx.Last("loginTwitterToken").Body, `"create_user":true`) {
		t.Errorf("login body = %s", fx.Last("loginTwitterToken").Body)
	}
	fx.On("getScheduledAudioBroadcasts", `null`)
	if list, err = s.GetScheduledSpaces(ctx); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}

	if err = s.CancelScheduledSpace(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "cancel", fx.Last("cancelScheduledAudioBroadcast").Body, `{"broadcast_id":"b1","cookie":"PCOOKIE"}`)
	fx.OnStatus("cancelScheduledAudioBroadcast", 404, `{}`)
	if err = s.CancelScheduledSpace(ctx, "b1"); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
}

func TestSpacesJoin(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	sp, err := s.GetSpace(ctx, spacesTestID)
	if err != nil {
		t.Fatal(err)
	}
	fx.On("audiospace/join", `{"session_uuid":"su1","can_auto_join":true}`)
	fx.On("audiospace/request/submit", `{"session_uuid":"su2"}`)

	joined, err := s.Join(ctx, sp, nil)
	if err != nil || jsonx.Str(joined, "session_uuid") != "su1" {
		t.Fatal(joined, err)
	}
	// Chatman gets the access token the stream's chat token was
	// exchanged for; the raw one earns `invalid secretvalue`.
	spacesSameJSON(t, "accessChat", fx.Last("/api/v2/accessChat").Body, `{"chat_token":"RAWCHAT","cookie":"PCOOKIE"}`)
	spacesSameJSON(t, "join", spacesNoNTP(t, fx.Last("audiospace/join").Body),
		`{"broadcast_id":"1DXGydznBYWKM","join_as_admin":false,"should_auto_join":true,"chat_token":"CHATACCESS"}`)

	uuid, err := s.RequestToSpeak(ctx, sp)
	if err != nil || uuid != "su2" {
		t.Fatal(uuid, err)
	}
	spacesSameJSON(t, "submit", spacesNoNTP(t, fx.Last("request/submit").Body), `{"broadcast_id":"1DXGydznBYWKM","chat_token":"CHATACCESS"}`)
	fx.On("audiospace/request/submit", `{}`)
	if _, err = s.RequestToSpeak(ctx, sp); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace without a session, got %v", err)
	}

	// When the exchange is refused the raw token is the best there is.
	fx.OnStatus("/api/v2/accessChat", 403, `{}`)
	if _, err = s.Join(ctx, sp, &JoinOptions{AsAdmin: true, NoAutoJoin: true}); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "join", spacesNoNTP(t, fx.Last("audiospace/join").Body),
		`{"broadcast_id":"1DXGydznBYWKM","join_as_admin":true,"should_auto_join":false,"chat_token":"RAWCHAT"}`)

	if _, err = s.Join(ctx, &Space{MediaKey: "28_99"}, nil); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace for a Space without id, got %v", err)
	}
	if _, err = s.Join(ctx, nil, nil); err == nil {
		t.Fatal("a nil Space must be refused")
	}
}

func TestSpacesModeration(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	url := "https://x.com/i/spaces/" + spacesTestID

	for _, tc := range []struct {
		endpoint string
		call     func() error
		want     string // the body, chat token and NTP fields aside
	}{
		{"audiospace/admin/muteSpace", func() error { return s.MuteSpace(ctx, url) }, `{"broadcast_id":"1DXGydznBYWKM"}`},
		{"audiospace/admin/unmuteSpace", func() error { return s.UnmuteSpace(ctx, url) }, `{"broadcast_id":"1DXGydznBYWKM"}`},
		{"audiospace/admin/setAudiospaceSettings", func() error { return s.SetSpaceSettings(ctx, url, SpaceSpeakersFollowed) },
			`{"broadcast_id":"1DXGydznBYWKM","conversation_controls":1,"topics":[],"mentioned_twitter_user_ids":[]}`},
		{"audiospace/admin/addAdmin", func() error { return s.AddAdmin(ctx, url, "7") }, `{"broadcast_id":"1DXGydznBYWKM","twitter_user_id":"7"}`},
		{"audiospace/removeAdmin", func() error { return s.RemoveAdmin(ctx, url, "7", "host-su") },
			`{"broadcast_id":"1DXGydznBYWKM","twitter_user_id":"7","session_uuid":"host-su"}`},
		{"audiospace/muteSpeaker", func() error { return s.MuteSpeaker(ctx, url, "su") }, `{"broadcast_id":"1DXGydznBYWKM","session_uuid":"su"}`},
		{"audiospace/unmuteSpeaker", func() error { return s.UnmuteSpeaker(ctx, url, "su") }, `{"broadcast_id":"1DXGydznBYWKM","session_uuid":"su"}`},
		{"audiospace/request/approve", func() error { return s.Approve(ctx, "su", url) }, `{"session_uuid":"su"}`},
		{"audiospace/request/approve", func() error { return s.Approve(ctx, "su", "") }, `{"session_uuid":"su"}`},
		{"audiospace/request/reject", func() error { return s.Reject(ctx, "su", url) }, `{"session_uuid":"su"}`},
		{"audiospace/request/reject", func() error { return s.Reject(ctx, "su", "") }, `{"session_uuid":"su"}`},
		{"audiospace/request/cancel", func() error { return s.CancelSpeakerRequest(ctx, url, "su") }, `{"broadcast_id":"1DXGydznBYWKM","session_uuid":"su"}`},
		{"audiospace/admin/removeParticipant", func() error { return s.RemoveParticipant(ctx, url, []string{"7"}) },
			`{"broadcast_id":"1DXGydznBYWKM","twitter_user_ids":["7"]}`},
		{"audiospace/raiseHand", func() error { return s.RaiseHand(ctx, url, "su") }, `{"broadcast_id":"1DXGydznBYWKM","session_uuid":"su","emoji":"✋"}`},
		{"audiospace/lowerHand", func() error { return s.LowerHand(ctx, url, "su") }, `{"broadcast_id":"1DXGydznBYWKM","session_uuid":"su"}`},
	} {
		if err := tc.call(); err != nil {
			t.Errorf("%s: %v", tc.endpoint, err)
			continue
		}
		got := fx.Last("guest-cf.pscp.tv")
		if got.URL != "https://guest-cf.pscp.tv/api/v1/"+tc.endpoint {
			t.Errorf("%s went to %s", tc.endpoint, got.URL)
		}
		body, taken := spacesTake(t, got.Body, "chat_token", "ntpForBroadcasterFrame", "ntpForLiveFrame")
		spacesSameJSON(t, tc.endpoint, body, tc.want)
		if taken["chat_token"] != "CHATACCESS" {
			t.Errorf("%s: chat_token = %v", tc.endpoint, taken["chat_token"])
		}
	}

	fx.On("audiospace/call/status", `{"guest_sessions":[{"session_uuid":"su","session_state":2}]}`)
	status, err := s.GetCallStatus(ctx, url)
	if err != nil || jsonx.Str(status, "guest_sessions", 0, "session_uuid") != "su" {
		t.Fatal(status, err)
	}
	spacesSameJSON(t, "call/status", fx.Last("audiospace/call/status").Body,
		`{"broadcast_id":"1DXGydznBYWKM","include_non_active_sessions":true,"chat_token":"CHATACCESS"}`)

	fx.OnStatus("audiospace/admin/muteSpace", 403, `{"msg":"not the host"}`)
	if err = s.MuteSpace(ctx, url); !errors.Is(err, ErrSpace) {
		t.Fatalf("want ErrSpace, got %v", err)
	}
}

// The admin calls resolve the chat token every time; the per-session ones
// go out with the token chatman holds, as in twifork.
func TestSpacesChatmanBinding(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	lookups := func() int { return fx.Count("AudioSpaceById") }

	s := New(c)
	if err := s.Approve(ctx, "su", ""); err == nil || len(fx.Calls()) != 0 {
		t.Fatalf("Approve without a Space on a fresh facade must fail without a request: %v", err)
	}
	// A per-session call on a fresh facade has no token to carry.
	if err := s.MuteSpeaker(ctx, spacesTestID, "su"); !errors.Is(err, ErrSpace) || lookups() != 0 {
		t.Fatalf("a fresh facade has nothing to send: %v, %d lookups", err, lookups())
	}
	if err := s.MuteSpace(ctx, spacesTestID); err != nil || lookups() != 1 {
		t.Fatalf("admin calls resolve the token: %v, %d lookups", err, lookups())
	}
	if err := s.RaiseHand(ctx, "https://x.com/i/spaces/"+spacesTestID, "su"); err != nil || lookups() != 1 {
		t.Fatalf("per-session calls use the held token: %v, %d lookups", err, lookups())
	}
	if err := s.MuteSpace(ctx, spacesTestID); err != nil || lookups() != 2 {
		t.Fatalf("admin calls refresh the token: %v, %d lookups", err, lookups())
	}

	// Another Space takes chatman over; per-session calls follow it.
	fx.OnFunc("AudioSpaceById", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Query["variables"], `"id":"other"`) {
			return 200, `{"data":{"audioSpace":{"metadata":{"rest_id":"other"},"chat":{"chat_token":"OTHERRAW"}}}}`
		}
		return 200, spacesTestSpace
	})
	fx.OnFunc("/api/v2/accessChat", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Body, "OTHERRAW") {
			return 200, `{"access_token":"OTHERACCESS"}`
		}
		return 200, spacesTestAccess
	})
	if err := s.MuteSpace(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if err := s.LowerHand(ctx, spacesTestID, "su"); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "held token", fx.Last("audiospace/lowerHand").Body,
		`{"session_uuid":"su","broadcast_id":"1DXGydznBYWKM","chat_token":"OTHERACCESS"}`)

	// Chatman has its own Periscope login, as in twifork: two logins.
	if n := fx.Count("AuthenticatePeriscope"); n != 2 {
		t.Errorf("%d Periscope logins, want 2", n)
	}
}

func TestWaitForSpeaker(t *testing.T) {
	c, fx := spacesFake(t)
	s := New(c)
	var polls atomic.Int32
	fx.OnFunc("audiospace/call/status", func(fakex.Call) (int, string) {
		switch polls.Add(1) {
		case 1:
			return 200, `{"guest_sessions":[{"session_uuid":"su","session_state":2},{"session_uuid":"other","session_state":4}]}`
		case 2:
			return 500, `chatman hiccup`
		}
		return 200, `{"guest_sessions":[{"session_uuid":"su","session_state":4,"twitter_user_id":"7"}]}`
	})
	guest, err := s.WaitForSpeaker(context.Background(), spacesTestID, "su", &WaitForSpeakerOptions{Interval: time.Millisecond})
	if err != nil || jsonx.Str(guest, "twitter_user_id") != "7" || polls.Load() != 3 {
		t.Fatalf("guest = %v, err = %v after %d polls", guest, err, polls.Load())
	}
	// The Space is resolved afresh on every poll, as in twifork.
	if n := fx.Count("AudioSpaceById"); n != 3 {
		t.Errorf("%d Space lookups", n)
	}

	// Running out of time is no error: nil, nil.
	if guest, err = s.WaitForSpeaker(context.Background(), spacesTestID, "never", &WaitForSpeakerOptions{Timeout: 20 * time.Millisecond, Interval: time.Millisecond}); err != nil || guest != nil {
		t.Fatalf("want nil, nil on timeout, got %v, %v", guest, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = s.WaitForSpeaker(ctx, spacesTestID, "never", &WaitForSpeakerOptions{Interval: time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want the deadline, got %v", err)
	}
}

func TestStreamLiveChat(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	s := New(c)
	fx.On("/live-chat", "\n{\"userId\":\"1\"}\r\n\nnot json\n{}\n[1]\n{\"controlType\":2}")

	var events []map[string]any
	for ev, err := range s.StreamLiveChat(ctx, "https://x.com/i/spaces/"+spacesTestID, nil) {
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	if len(events) != 2 || jsonx.Str(events[0], "userId") != "1" || jsonx.Int(events[1], "controlType") != 2 {
		t.Fatalf("bad events: %v", events)
	}
	call := fx.Last("/live-chat")
	sessionID, hasSession := call.Query["sessionId"]
	if !strings.HasPrefix(call.URL, "https://x.com/live-chat?") || call.Query["broadcastId"] != spacesTestID || !hasSession || sessionID != "" ||
		len(call.Query) != 2 {
		t.Errorf("bad request: %s", call.URL)
	}
	// /live-chat answers 401 without the transaction id and the CSRF token.
	if h := call.Header; h.Get("X-Client-Transaction-Id") == "" || h.Get("X-Csrf-Token") != "csrf" ||
		!strings.Contains(h.Get("Cookie"), "auth_token=tok") || !strings.HasPrefix(h.Get("Authorization"), "Bearer ") {
		t.Errorf("bad headers: %v", h)
	}

	n := 0
	for range s.StreamLiveChat(ctx, spacesTestID, &LiveChatOptions{SessionID: "sess", Cursor: "c1", Replay: true}) {
		n++
		break
	}
	if q := fx.Last("/live-chat").Query; n != 1 || q["sessionId"] != "sess" || q["cursor"] != "c1" || q["replay"] != "1" {
		t.Errorf("stopped after %d events, query %v", n, q)
	}

	fx.OnStatus("/live-chat", 403, `gated`)
	n = 0
	for ev, err := range s.StreamLiveChat(ctx, spacesTestID, nil) {
		n++
		var apiErr *twitg0.APIError
		if ev != nil || !errors.As(err, &apiErr) || apiErr.Kind != ErrSpace || apiErr.StatusCode != 403 {
			t.Fatalf("want ErrSpace with status 403, got %v, %v", ev, err)
		}
	}
	if n != 1 {
		t.Fatalf("a refused stream must yield its error once, got %d pairs", n)
	}
	for _, err := range s.StreamLiveChat(ctx, "", nil) {
		if err == nil || errors.Is(err, ErrSpace) {
			t.Fatalf("want an argument error, got %v", err)
		}
	}
}

func TestSpacesSharing(t *testing.T) {
	c, fx := spacesFake(t)
	ctx := context.Background()
	s := New(c)
	fx.On("POST https://x.com/i/api/graphql/", `{"data":{"ok":true}}`)
	url := "https://x.com/i/spaces/" + spacesTestID

	for _, tc := range []struct {
		op   string
		call func() error
		want string
	}{
		{"AudioSpaceAddSharing", func() error { return s.AddSharing(ctx, url, "t9") },
			`{"variables":{"audio_space_id":"1DXGydznBYWKM","sharing":{"shared_tweet":{"tweet_id":"t9"}}},"queryId":"G0NcfBzL8WWWg7KYRzVjUg"}`},
		{"AudioSpaceDeleteSharing", func() error { return s.DeleteSharing(ctx, url, "sh1") },
			`{"variables":{"audio_space_id":"1DXGydznBYWKM","sharing_id":"sh1"},"queryId":"YMbfLMTUUEzEEMibvvR26Q"}`},
		{"SubscribeToScheduledSpace", func() error { return s.SubscribeScheduled(ctx, url) },
			`{"variables":{"id":"1DXGydznBYWKM"},"queryId":"Sxn4YOlaAwEKjnjWV0h7Mw"}`},
		{"UnsubscribeFromScheduledSpace", func() error { return s.UnsubscribeScheduled(ctx, url) },
			`{"variables":{"id":"1DXGydznBYWKM"},"queryId":"Zevhh76Msw574ZSs2NQHGQ"}`},
	} {
		if err := tc.call(); err != nil {
			t.Errorf("%s: %v", tc.op, err)
			continue
		}
		call := fx.Last("/" + tc.op)
		if call.Method != "POST" {
			t.Errorf("%s was a %s", tc.op, call.Method)
		}
		spacesSameJSON(t, tc.op, call.Body, tc.want)
	}

	// Only the HTTP status decides, as in twifork: errors in a 200 body are
	// no failure.
	fx.On("AudioSpaceAddSharing", `{"errors":[{"message":"GRAPHQL_VALIDATION_FAILED"}]}`)
	if err := s.AddSharing(ctx, url, "t9"); err != nil {
		t.Fatalf("a 200 answer is a success, got %v", err)
	}

	if err := s.AssociateTweetWithBroadcast(ctx, url, "t9", false); err != nil {
		t.Fatal(err)
	}
	spacesSameJSON(t, "associate", fx.Last("associateTweetWithBroadcast").Body,
		`{"broadcast_id":"1DXGydznBYWKM","tweet_id":"t9","tweet_external":false,"cookie":"PCOOKIE"}`)
}

// spacesFresh drops the cached facade, as an account switch would, so the
// next call starts without a Periscope login.
func spacesFresh(c *twitg0.Client) *Spaces {
	c.SetCookies(c.Cookies())
	return New(c)
}
