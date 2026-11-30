package dm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// newDMTestClient is newTestClient for an account whose id resolves to 42.
func newDMTestClient(t *testing.T) (*twitg0.Client, *fakex.X) {
	t.Helper()
	c, fx := fakex.NewClient(t)
	fx.On("account/settings.json", `{"screen_name":"gopher"}`)
	fx.On("UserByScreenName", fakex.UserJSON)
	return c, fx
}

// dmBody decodes the JSON body of the last call matching match.
func dmBody(t *testing.T, fx *fakex.X, match string) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(fx.Last(match).Body), &body); err != nil {
		t.Fatalf("body of %s: %v", match, err)
	}
	return body
}

const dmSentJSON = `{"entries":[{"message":{"id":"100","time":"1700000000000","conversation_id":"7-42",
 "message_data":{"id":"100","time":"1700000000000","recipient_id":"7","sender_id":"42","text":"hi",
  "reply_data":{"id":"99","text":"yo"},
  "attachment":{"photo":{"media_url_https":"https://ton.twitter.com/1.1/ton/data/dm/100/200/a.jpg"}}}}}],
 "users":{"7":{"id_str":"7"},"42":{"id_str":"42"}}}`

func TestSendDM(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/new2.json", dmSentJSON)

	m, err := Send(ctx, c, "7", "hi", &SendOptions{MediaID: "555", ReplyTo: "99"})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "100" || m.Text != "hi" || m.SenderID != "42" || m.RecipientID != "7" || m.groupID != "" {
		t.Fatalf("bad message: %+v", m)
	}
	if m.RepliedToID() != "99" || m.RepliedToText() != "yo" || m.SentAt().UnixMilli() != 1700000000000 {
		t.Fatalf("bad reply data / time: %+v", m)
	}
	body := dmBody(t, fx, "dm/new2.json")
	want := map[string]any{
		"cards_platform": "Web-12", "conversation_id": "7-42", "dm_users": false, "include_cards": 1.0,
		"include_quote_count": true, "recipient_ids": false, "text": "hi", "media_id": "555", "reply_to_dm_id": "99",
	}
	if len(body) != len(want) {
		t.Errorf("body = %v", body)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%q] = %v, want %v", k, body[k], v)
		}
	}

	// Without the optional arguments the keys are left out, and ids X
	// omits fall back to the ones the call was made with.
	fx.On("dm/new2.json", `{"entries":[{"message":{"message_data":{"id":"101","time":"1","text":"x"}}}]}`)
	m, err = Send(ctx, c, "7", "x", nil)
	if err != nil || m.SenderID != "42" || m.RecipientID != "7" {
		t.Fatalf("fallback ids: %+v %v", m, err)
	}
	body = dmBody(t, fx, "dm/new2.json")
	if _, ok := body["media_id"]; ok {
		t.Error("media_id sent without a media")
	}
	if _, ok := body["reply_to_dm_id"]; ok {
		t.Error("reply_to_dm_id sent without a reply")
	}

	fx.On("dm/new2.json", `{"entries":[]}`)
	if _, err = Send(ctx, c, "7", "x", nil); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter for an answer without a message, got %v", err)
	}
}

func TestMessageMethods(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/new2.json", dmSentJSON)
	fx.On("useDMReactionMutationAddMutation", `{"data":{"create_dm_reaction":{"__typename":"CreateDMReactionSuccess"}}}`)
	fx.On("useDMReactionMutationRemoveMutation", `{"data":{"delete_dm_reaction":{"__typename":"DeleteDMReactionSuccess"}}}`)
	fx.On("DMMessageDeleteMutation", `{"data":{"dm_message_hide_delete":"Done"}}`)

	// A message we received: the partner is its sender.
	in := newMessage(c, map[string]any{"id": "100", "time": "1", "text": "hi"}, "7", "42")
	if _, err := in.Reply(ctx, "re", "9"); err != nil {
		t.Fatal(err)
	}
	body := dmBody(t, fx, "dm/new2.json")
	if body["conversation_id"] != "7-42" || body["reply_to_dm_id"] != "100" || body["media_id"] != "9" || body["text"] != "re" {
		t.Errorf("reply body = %v", body)
	}
	// A message we sent: the partner is its recipient.
	out := newMessage(c, map[string]any{"id": "101"}, "42", "8")
	if _, err := out.Reply(ctx, "re", ""); err != nil {
		t.Fatal(err)
	}
	if body = dmBody(t, fx, "dm/new2.json"); body["conversation_id"] != "8-42" {
		t.Errorf("reply to own message went to %v", body["conversation_id"])
	}
	if _, err := newMessage(c, map[string]any{"id": "102"}, "42", "").Reply(ctx, "re", ""); err == nil {
		t.Error("reply without a known partner must fail")
	}

	if err := in.AddReaction(ctx, "\U0001F44D"); err != nil {
		t.Fatal(err)
	}
	body = dmBody(t, fx, "useDMReactionMutationAddMutation")
	v, _ := body["variables"].(map[string]any)
	if body["queryId"] != "VyDyV9pC2oZEj6g52hgnhA" || v["messageId"] != "100" || v["conversationId"] != "7-42" ||
		jsonx.Str(v, "reactionTypes", 0) != "Emoji" || jsonx.Str(v, "emojiReactions", 0) != "\U0001F44D" {
		t.Errorf("add reaction body = %v", body)
	}

	group := newGroupMessage(c, map[string]any{"id": "103"}, "7", "G1")
	if err := group.RemoveReaction(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	v, _ = dmBody(t, fx, "useDMReactionMutationRemoveMutation")["variables"].(map[string]any)
	if v["messageId"] != "103" || v["conversationId"] != "G1" || jsonx.Str(v, "emojiReactions", 0) != "x" {
		t.Errorf("remove reaction variables = %v", v)
	}

	if err := in.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	body = dmBody(t, fx, "DMMessageDeleteMutation")
	if jsonx.Str(body, "variables", "messageId") != "100" || body["queryId"] != "BJ6DtxA2llfjnRoRjaiIiw" {
		t.Errorf("delete body = %v", body)
	}

	// The response is handed back unread: errors in a 200 body are no failure.
	fx.On("DMMessageDeleteMutation", `{"errors":[{"message":"nope","code":349}]}`)
	if err := Delete(ctx, c, "100"); err != nil {
		t.Fatalf("a 200 answer is a success, got %v", err)
	}
	fx.On("useDMReactionMutationAddMutation", `{"errors":[{"message":"already reacted"}]}`)
	if err := in.AddReaction(ctx, "x"); err != nil {
		t.Fatalf("a 200 answer is a success, got %v", err)
	}
}

func TestMessageAttachment(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("ton.twitter.com", `bytes`)

	m := newMessage(c, map[string]any{"id": "1", "attachment": map[string]any{
		"card":  "not an object",
		"video": map[string]any{"media_url": "https://ton.twitter.com/v.mp4"},
	}}, "7", "42")
	if m.AttachmentURL() != "https://ton.twitter.com/v.mp4" {
		t.Fatalf("attachment url = %q", m.AttachmentURL())
	}
	data, err := m.DownloadAttachment(ctx)
	if err != nil || string(data) != "bytes" {
		t.Fatalf("download: %q %v", data, err)
	}
	call := fx.Last("ton.twitter.com")
	if !strings.Contains(call.Header.Get("Cookie"), "auth_token=tok") || !strings.HasPrefix(call.Header.Get("Authorization"), "Bearer ") {
		t.Errorf("the download must carry the session: %v", call.Header)
	}
	if call.Header.Get("Content-Type") != "" {
		t.Errorf("content type on a GET: %v", call.Header)
	}

	// The status is not looked at: the body of the refusal comes back.
	fx.OnStatus("ton.twitter.com", 404, `gone`)
	if data, err = m.DownloadAttachment(ctx); err != nil || string(data) != "gone" {
		t.Fatalf("download of a refused file: %q %v", data, err)
	}
	if _, err = newMessage(c, map[string]any{"id": "2"}, "7", "42").DownloadAttachment(ctx); err == nil {
		t.Fatal("a message without attachment must fail")
	}
}

func TestGetDMHistory(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.OnFunc("dm/conversation/7-42.json", func(call fakex.Call) (int, string) {
		switch call.Query["max_id"] {
		case "":
			return 200, `{"conversation_timeline":{"status":"HAS_MORE","entries":[
			 {"trust_conversation":{"id":"12"}},
			 {"message":{"id":"11","message_data":{"id":"11","time":"2","text":"b","sender_id":"7","recipient_id":"42"}}},
			 {"message":{"id":"10","message_data":{"id":"10","time":"1","text":"a","sender_id":"42"}}}]}}`
		case "10":
			return 200, `{"conversation_timeline":{"status":"AT_END","entries":[
			 {"message":{"id":"9","message_data":{"id":"9","time":"0","text":"first","sender_id":"7","recipient_id":"42"}}}]}}`
		}
		return 200, `{"conversation_timeline":{"status":"AT_END"}}`
	})

	page, err := GetHistory(ctx, c, "7", "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].ID != "11" || page.Items[0].RecipientID != "42" || page.Items[1].SenderID != "42" || page.NextCursor != "10" {
		t.Fatalf("bad page: %+v next=%q", page.Items, page.NextCursor)
	}
	q := fx.Last("dm/conversation/7-42.json").Query
	if q["context"] != "FETCH_DM_CONVERSATION_HISTORY" || q["include_conversation_info"] != "true" {
		t.Errorf("query = %v", q)
	}
	if _, ok := q["max_id"]; ok {
		t.Error("max_id sent on the first page")
	}

	var texts []string
	for m, err := range page.All(ctx) {
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, m.Text)
	}
	if strings.Join(texts, ",") != "b,a,first" {
		t.Fatalf("walked %v", texts)
	}
	if fx.Last("dm/conversation/7-42.json").Query["max_id"] != "9" {
		t.Error("the last page was not asked for by the oldest message id")
	}
}

func TestGetDMInbox(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/inbox_initial_state.json", `{"inbox_initial_state":{"cursor":"not-a-paging-token",
	 "inbox_timelines":{"trusted":{"status":"HAS_MORE","min_entry_id":"900"}},
	 "conversations":{
	  "7-42":{"conversation_id":"7-42","type":"ONE_TO_ONE","sort_timestamp":"1000","trusted":true,"last_read_event_id":"5",
	   "participants":[{"user_id":"7"},{"user_id":"42"}]},
	  "42-42":{"conversation_id":"42-42","type":"ONE_TO_ONE","sort_timestamp":"3000","participants":[{"user_id":"42"}]},
	  "G1":{"conversation_id":"G1","type":"GROUP_DM","name":"gophers","sort_timestamp":"soon","sort_event_id":"2000","muted":true,
	   "participants":[{"user_id":"7"},{"user_id":"8"},{"user_id":"42"}]}}}}`)
	fx.OnFunc("dm/inbox_timeline/trusted.json", func(call fakex.Call) (int, string) {
		if call.Query["max_id"] == "900" {
			return 200, `{"inbox_timeline":{"status":"HAS_MORE","min_entry_id":"800",
			 "conversations":{"9-42":{"conversation_id":"9-42","type":"ONE_TO_ONE","participants":[{"user_id":"9"},{"user_id":"42"}]}}}}`
		}
		return 200, `{"user_events":{"cursor":"again","inbox_timelines":{"trusted":{"status":"AT_END","min_entry_id":"700"}},
		 "conversations":{"3-42":{"conversation_id":"3-42","type":"ONE_TO_ONE","participants":[{"user_id":"3"},{"user_id":"42"}]}}}}`
	})

	page, err := GetInbox(ctx, c, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 3 || page.NextCursor != "900" {
		t.Fatalf("bad page: %v next=%q", page.Items, page.NextCursor)
	}
	self, group, one := page.Items[0], page.Items[1], page.Items[2]
	if self.ID != "42-42" || self.PartnerID != "42" || self.IsGroup {
		t.Errorf("conversation with yourself: %+v", self)
	}
	if group.ID != "G1" || !group.IsGroup || group.Name != "gophers" || group.PartnerID != "" || !group.Muted || len(group.ParticipantIDs) != 3 {
		t.Errorf("group: %+v", group)
	}
	if one.ID != "7-42" || one.PartnerID != "7" || !one.Trusted || one.LastReadEventID != "5" || one.Type != "ONE_TO_ONE" {
		t.Errorf("one to one: %+v", one)
	}
	q := fx.Last("dm/inbox_initial_state.json").Query
	if q["include_groups"] != "true" || q["filter_low_quality"] != "false" || q["include_quality"] != "all" || q["supports_reactions"] != "true" {
		t.Errorf("query = %v", q)
	}

	page, err = page.Next(ctx)
	if err != nil || page.Len() != 1 || page.Items[0].PartnerID != "9" || page.NextCursor != "800" {
		t.Fatalf("page 2: %+v %v", page, err)
	}
	if fx.Count("dm/inbox_initial_state.json") != 1 {
		t.Error("the first-page endpoint was asked for a later page")
	}
	page, err = page.Next(ctx)
	if err != nil || page.Len() != 1 || page.Items[0].PartnerID != "3" || page.NextCursor != "" {
		t.Fatalf("page 3: %+v %v", page, err)
	}
	if fx.Last("dm/inbox_timeline/trusted.json").Query["max_id"] != "800" {
		t.Error("page 3 was not asked for by min_entry_id")
	}
	// AT_END stops the walk although X sent a cursor again.
	page, err = page.Next(ctx)
	if err != nil || page.Len() != 0 || fx.Count("dm/inbox_timeline/trusted.json") != 2 {
		t.Fatalf("walked past the end: %+v %v", page, err)
	}
}

func TestConversationMethods(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/conversation/", `{"conversation_timeline":{"entries":[
	 {"message":{"message_data":{"id":"1","time":"1","text":"a","sender_id":"7"}}}]}}`)
	fx.OnStatus("/delete.json", 204, ``)

	one := newConversation(c, map[string]any{"conversation_id": "7-42", "type": "ONE_TO_ONE",
		"participants": []any{map[string]any{"user_id": "42"}, map[string]any{"user_id": "7"}}}, "42")
	page, err := one.GetHistory(ctx, "")
	if err != nil || page.Len() != 1 || page.Items[0].groupID != "" {
		t.Fatalf("history: %+v %v", page, err)
	}
	if !strings.Contains(fx.Last("dm/conversation/").URL, "/dm/conversation/7-42.json") {
		t.Errorf("one to one history went to %s", fx.Last("dm/conversation/").URL)
	}

	group := newConversation(c, map[string]any{"conversation_id": "G1", "type": "GROUP_DM"}, "42")
	page, err = group.GetHistory(ctx, "50")
	if err != nil || page.Len() != 1 || page.Items[0].groupID != "G1" {
		t.Fatalf("group history: %+v %v", page, err)
	}
	call := fx.Last("dm/conversation/")
	if !strings.Contains(call.URL, "/dm/conversation/G1.json") || call.Query["max_id"] != "50" {
		t.Errorf("group history went to %s", call.URL)
	}

	if err = group.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	call = fx.Last("/delete.json")
	if call.Method != "POST" || !strings.HasSuffix(call.URL, "/dm/conversation/G1/delete.json") ||
		call.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || call.Body != "" {
		t.Errorf("delete call = %+v", call)
	}
}

func TestMessageTextIsUnescaped(t *testing.T) {
	m := newMessage(nil, map[string]any{"id": "1", "text": "a &amp; b &lt;3", "reply_data": map[string]any{"text": "x &gt; y"}}, "7", "42")
	if m.Text != "a & b <3" || m.RepliedToText() != "x > y" {
		t.Fatalf("%q / %q", m.Text, m.RepliedToText())
	}
}
