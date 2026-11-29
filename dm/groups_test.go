package dm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const groupJSON = `{"conversation_timeline":{"status":"AT_END",
 "entries":[
  {"join_conversation":{"id":"19"}},
  {"message":{"id":"21","conversation_id":"G1","message_data":{"id":"21","time":"2","text":"second","sender_id":"8"}}},
  {"message":{"id":"20","conversation_id":"G1","message_data":{"id":"20","time":"1","text":"first","sender_id":"42"}}}],
 "users":{
  "5":{"id_str":"5","name":"Left","screen_name":"left"},
  "42":{"id_str":"42","name":"Gopher","screen_name":"gopher"},
  "8":{"id_str":"8","name":"Eight","screen_name":"eight","followers_count":3}},
 "conversations":{"G1":{"conversation_id":"G1","type":"GROUP_DM","name":"gophers",
  "participants":[{"user_id":"8"},{"user_id":"42"},{"user_id":"77"}]}}}}`

func TestCreateGroup(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/new2.json", `{"entries":[{"conversation_create":{"conversation_id":"G1"}},
	 {"message":{"id":"20","conversation_id":"G1","message_data":{"id":"20","text":"first"}}}],
	 "conversations":{"G1":{"conversation_id":"G1"}}}`)
	fx.On("dm/conversation/G1.json", groupJSON)

	g, err := CreateGroup(ctx, c, []string{"8", "77"}, "first", "555")
	if err != nil {
		t.Fatal(err)
	}
	// The roster is `participants`, in that order: 5 only shows up because
	// it authored something in the timeline, 77 was not admitted.
	if g.ID != "G1" || g.Name != "gophers" || len(g.Members) != 2 || g.Members[0].ID != "8" || g.Members[1].ScreenName != "gopher" {
		t.Fatalf("bad group: %+v %v", g, g.Members)
	}
	if g.Members[0].FollowersCount != 3 || g.Members[0].Name != "Eight" {
		t.Errorf("member not built from the v1.1 user: %+v", g.Members[0])
	}
	body := dmBody(t, fx, "dm/new2.json")
	if body["recipient_ids"] != "8,77" || body["text"] != "first" || body["media_id"] != "555" || body["dm_users"] != false {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["conversation_id"]; ok {
		t.Error("a new group is addressed by recipients, not by conversation")
	}

	// No message entry: the conversation id comes from `conversations`.
	fx.On("dm/new2.json", `{"entries":[],"conversations":{"G1":{}}}`)
	if g, err = CreateGroup(ctx, c, []string{"8", "77"}, "first", ""); err != nil || g.ID != "G1" {
		t.Fatalf("fallback: %+v %v", g, err)
	}
	// As in twifork the last message entry decides.
	fx.On("dm/new2.json", `{"entries":[{"message":{"conversation_id":"G0"}},{"message":{"conversation_id":"G1"}}]}`)
	if g, err = CreateGroup(ctx, c, []string{"8", "77"}, "first", ""); err != nil || g.ID != "G1" {
		t.Fatalf("last entry: %+v %v", g, err)
	}
	fx.On("dm/new2.json", `{}`)
	if _, err = CreateGroup(ctx, c, []string{"8", "77"}, "first", ""); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
	n := fx.Count("dm/new2.json")
	if _, err = CreateGroup(ctx, c, nil, "first", ""); err == nil || fx.Count("dm/new2.json") != n {
		t.Fatalf("empty userIDs must fail before any request, got %v", err)
	}
}

func TestGroupBeforeTimelineSettles(t *testing.T) {
	c, fx := newDMTestClient(t)
	// A fresh group: no name, and not listed in `conversations` yet.
	fx.On("dm/conversation/G2.json", `{"conversation_timeline":{"users":{"8":{"id_str":"8"},"42":{"id_str":"42"}}}}`)
	g, err := GetGroup(context.Background(), c, "G2")
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "" || len(g.Members) != 2 || g.Members[0].ID != "42" || g.Members[1].ID != "8" {
		t.Fatalf("bad group: %+v %v", g, g.Members)
	}

	fx.On("dm/conversation/G3.json", `{}`)
	if g, err = GetGroup(context.Background(), c, "G3"); err != nil || g.ID != "G3" || len(g.Members) != 0 {
		t.Fatalf("empty answer: %+v %v", g, err)
	}
}

func TestGroupMessages(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/conversation/G1.json", groupJSON)
	fx.On("dm/new2.json", `{"entries":[{"message":{"id":"30","conversation_id":"G1",
	 "message_data":{"id":"30","time":"3","text":"hello","sender_id":"42"}}}]}`)

	g, err := GetGroup(ctx, c, "G1")
	if err != nil {
		t.Fatal(err)
	}
	m, err := g.SendMessage(ctx, "hello", &SendOptions{MediaID: "555", ReplyTo: "21"})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "30" || m.GroupID != "G1" || m.SenderID != "42" || m.RecipientID != "" {
		t.Fatalf("bad message: %+v", m)
	}
	body := dmBody(t, fx, "dm/new2.json")
	if body["conversation_id"] != "G1" || body["recipient_ids"] != false || body["media_id"] != "555" || body["reply_to_dm_id"] != "21" {
		t.Errorf("body = %v", body)
	}

	page, err := g.GetHistory(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].Text != "second" || page.Items[0].SenderID != "8" || page.Items[1].GroupID != "G1" || page.NextCursor != "20" {
		t.Fatalf("bad history: %+v next=%q", page.Items, page.NextCursor)
	}
	if _, err = page.Next(ctx); err != nil || fx.Last("dm/conversation/G1.json").Query["max_id"] != "20" {
		t.Fatalf("next page: %v %v", err, fx.Last("dm/conversation/G1.json").Query)
	}

	// A reply to a group message stays in the group.
	if _, err = page.Items[0].Reply(ctx, "re", ""); err != nil {
		t.Fatal(err)
	}
	body = dmBody(t, fx, "dm/new2.json")
	if body["conversation_id"] != "G1" || body["reply_to_dm_id"] != "21" {
		t.Errorf("reply body = %v", body)
	}
	if got, err := page.Items[0].Group(ctx); err != nil || got.Name != "gophers" {
		t.Fatalf("message group: %+v %v", got, err)
	}

	// X leaving the sender out: we sent it.
	fx.On("dm/new2.json", `{"entries":[{"message":{"message_data":{"id":"31","text":"x"}}}]}`)
	if m, err = SendToGroup(ctx, c, "G1", "x", nil); err != nil || m.SenderID != "42" {
		t.Fatalf("sender fallback: %+v %v", m, err)
	}
}

func TestGroupMembersAndName(t *testing.T) {
	c, fx := newDMTestClient(t)
	ctx := context.Background()
	fx.On("dm/conversation/G1.json", groupJSON)
	fx.On("AddParticipantsMutation", `{"data":{"add_participants":{"__typename":"AddParticipantsSuccess"}}}`)
	fx.OnStatus("/update_name.json", 204, ``)

	g, err := GetGroup(ctx, c, "G1")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.AddMembers(ctx, []string{"9", "10"}); err != nil {
		t.Fatal(err)
	}
	body := dmBody(t, fx, "AddParticipantsMutation")
	ids := jsonx.Strs(body, "variables", "addedParticipants")
	if body["queryId"] != "oBwyQ0_xVbAQ8FAyG0pCRA" || jsonx.Str(body, "variables", "conversationId") != "G1" || strings.Join(ids, ",") != "9,10" {
		t.Errorf("body = %v", body)
	}
	// twifork returns the response whatever its body says, and sends an
	// empty list as it is.
	fx.On("AddParticipantsMutation", `{"errors":[{"message":"cannot add"}]}`)
	if err = g.AddMembers(ctx, nil); err != nil {
		t.Fatalf("a 200 answer is a success: %v", err)
	}
	if b := fx.Last("AddParticipantsMutation").Body; !strings.Contains(b, `"addedParticipants":[]`) {
		t.Errorf("empty list sent as %s", b)
	}

	if err = g.ChangeName(ctx, "go & friends"); err != nil || g.Name != "gophers" {
		t.Fatalf("rename: %q %v", g.Name, err)
	}
	call := fx.Last("/update_name.json")
	if call.Method != "POST" || !strings.HasSuffix(call.URL, "/dm/conversation/G1/update_name.json") ||
		call.Body != "name=go+%26+friends" || call.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("rename call = %+v", call)
	}

	if err = g.Update(ctx); err != nil || g.Name != "gophers" || len(g.Members) != 2 {
		t.Fatalf("update: %+v %v", g, err)
	}
}
