package lists

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

const listJSON = `{"id_str":"55","name":"Gophers","description":"go people","created_at":1700000000000,
 "mode":"Private","member_count":3,"subscriber_count":2,"following":true,"is_member":false,"muting":true,"pinning":true,
 "default_banner_media":{"media_info":{"original_img_url":"default.png"}}}`

func listCell(list string) string {
	return `{"entryId":"cell","item":{"itemContent":{"itemType":"TimelineTwitterList","list":` + list + `}}}`
}

func listModule(entryID string, cells ...string) string {
	return `{"entryId":"` + entryID + `","content":{"entryType":"TimelineTimelineModule","items":[` + strings.Join(cells, ",") + `]}}`
}

func listNames(lists []*List) string {
	names := make([]string, len(lists))
	for i, l := range lists {
		names[i] = l.Name
	}
	return strings.Join(names, ",")
}

func TestGetList(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.On("/ListByRestId?", `{"data":{"list":`+listJSON+`}}`)
	l, err := Get(ctx, c, "55")
	if err != nil {
		t.Fatal(err)
	}
	if l.ID != "55" || l.Name != "Gophers" || l.Description != "go people" || l.Mode != "Private" ||
		l.MemberCount != 3 || l.SubscriberCount != 2 || !l.Following || l.IsMember || !l.Muting || !l.Pinning {
		t.Fatalf("bad list: %+v", l)
	}
	if l.Banner["original_img_url"] != "default.png" || l.DefaultBanner["original_img_url"] != "default.png" {
		t.Errorf("banner = %v default = %v", l.Banner, l.DefaultBanner)
	}
	if got := l.CreatedAtTime(); got.Unix() != 1700000000 {
		t.Errorf("created at %v", got)
	}
	if l.String() != `<List id="55">` {
		t.Errorf("String() = %s", l)
	}
	fakex.BlcWantVars(t, fx.Last("/ListByRestId?"), `{"listId":"55"}`)

	// Seconds, a v1.1-style string and a custom banner.
	fx.On("/ListByRestId?", `{"data":{"list":{"id_str":"55","name":"","created_at":1700000000,
	 "default_banner_media":{"media_info":{"original_img_url":"default.png"}},
	 "custom_banner_media":{"media_info":{"original_img_url":"custom.png"}}}}}`)
	if err = l.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if l.Name != "" || l.CreatedAtTime().Unix() != 1700000000 || l.Banner["original_img_url"] != "custom.png" ||
		l.DefaultBanner["original_img_url"] != "default.png" {
		t.Fatalf("after Update: %+v", l)
	}
	str := newList(c, map[string]any{"id_str": "1", "name": "n", "created_at": "Thu Feb 11 18:04:38 +0000 2010"})
	if str.CreatedAtTime().Year() != 2010 || !newList(c, map[string]any{"id_str": "1", "name": "n"}).CreatedAtTime().IsZero() {
		t.Errorf("string created_at: %v", str.CreatedAtTime())
	}

	// A deleted or unknown id gets a shell with the id and nothing else.
	for _, body := range []string{`{"data":{"list":{"id_str":"55"}}}`, `{"data":{"list":{}}}`} {
		fx.On("/ListByRestId?", body)
		if _, err = Get(ctx, c, "55"); !errors.Is(err, twitg0.ErrNotFound) {
			t.Fatalf("%s: want ErrNotFound, got %v", body, err)
		}
	}
}

// No list key at all is twifork's ValueError, not "not found".
func TestGetListMissingKey(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/ListByRestId?", `{"data":{}}`)
	_, err := Get(context.Background(), c, "55")
	if err == nil || errors.Is(err, twitg0.ErrNotFound) || !strings.Contains(err.Error(), "invalid list id") {
		t.Fatalf("got %v", err)
	}
}

func TestListMutations(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("POST https://x.com/i/api/graphql/", `{"data":{"list":`+listJSON+`}}`)

	l, err := Create(ctx, c, "Gophers", &CreateListOptions{Description: "go people", IsPrivate: true})
	if err != nil || l.ID != "55" {
		t.Fatalf("created %v err=%v", l, err)
	}
	call := fx.Last("/CreateList")
	fakex.BlcWantVars(t, call, `{"isPrivate":true,"name":"Gophers","description":"go people"}`)
	if !strings.Contains(call.Body, `"features":{`) {
		t.Errorf("no features in %s", call.Body)
	}

	// Only what was set is sent, and an explicit "" / false counts as set.
	rust := "Rustaceans"
	if _, err = l.Edit(ctx, ListUpdate{Name: &rust}); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/UpdateList"), `{"listId":"55","name":"Rustaceans"}`)
	empty, public := "", false
	if _, err = Edit(ctx, c, "55", ListUpdate{Description: &empty, IsPrivate: &public}); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/UpdateList"), `{"listId":"55","description":"","isPrivate":false}`)

	if l, err = l.AddMember(ctx, "9"); err != nil || l.MemberCount != 3 {
		t.Fatalf("add member: %v err=%v", l, err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListAddMember"), `{"listId":"55","userId":"9"}`)
	if _, err = l.RemoveMember(ctx, "9"); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListRemoveMember"), `{"listId":"55","userId":"9"}`)

	fx.On("/ListRemoveMember", `{"errors":[{"message":"not a member"}],"data":{}}`)
	if _, err = l.RemoveMember(ctx, "9"); !errors.Is(err, twitg0.ErrTwitter) || !strings.Contains(err.Error(), "not a member") {
		t.Fatalf("want the body error, got %v", err)
	}
	fx.On("/ListAddMember", `{"data":{"list":{"id_str":"55"}}}`)
	if _, err = l.AddMember(ctx, "9"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	fx.On("POST https://x.com/i/api/graphql/", `{"data":{"done":"Done"}}`)
	if err = l.EditBanner(ctx, "m1"); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/EditListBanner"), `{"listId":"55","mediaId":"m1"}`)
	if err = l.DeleteBanner(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/DeleteListBanner"), `{"listId":"55"}`)
	if err = Delete(ctx, c, "55"); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/DeleteList"), `{"listId":"55"}`)

	// A 200 answer is a success even with an errors array, as in twifork.
	for _, body := range []string{`{"errors":[{"message":"no such list"}],"data":{}}`, `{"errors":[{"message":"x"}],"data":{"list_delete":null}}`} {
		fx.On("POST https://x.com/i/api/graphql/", body)
		if err = Delete(ctx, c, "55"); err != nil {
			t.Fatalf("Delete with %s: %v", body, err)
		}
		if err = EditBanner(ctx, c, "55", "m1"); err != nil {
			t.Fatalf("EditBanner with %s: %v", body, err)
		}
		if err = DeleteBanner(ctx, c, "55"); err != nil {
			t.Fatalf("DeleteBanner with %s: %v", body, err)
		}
	}
	fx.On("/DeleteList", `{"errors":[{"message":"no such list"}],"data":{}}`)
	fx.OnStatus("/DeleteList", 404, `{}`)
	if err = Delete(ctx, c, "55"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestGetLists(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	named := func(id, name string) string { return `{"id_str":"` + id + `","name":"` + name + `"}` }

	fx.On("/ListsManagementPageTimeline?", fakex.BlcTimeline(
		listModule("list-to-follow-module-1", listCell(named("1", "suggested"))),
		listModule("owned-subscribed-list-module-1",
			listCell(named("2", "mine")),
			listCell(`{"id_str":"3"}`), // unresolved shell
			`{"entryId":"empty-state","item":{"itemContent":{"itemType":"TimelineMessagePrompt"}}}`,
			listCell(named("4", "followed")),
			listCell(named("5", "another"))),
		fakex.BlcCursorEntry("cursor-bottom-1", "CUR")))
	page, err := GetAll(ctx, c, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if listNames(page.Items) != "mine,followed" || page.NextCursor != "CUR" {
		t.Fatalf("lists = %s next=%q", listNames(page.Items), page.NextCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/ListsManagementPageTimeline?"), `{"count":2}`)
	if page, err = page.Next(ctx); err != nil || listNames(page.Items) != "another" {
		t.Fatalf("overflow = %v err=%v", page, err)
	}

	// Without the entry ids the second module is the one.
	fx.On("/ListsManagementPageTimeline?", fakex.BlcTimeline(
		listModule("a", listCell(named("1", "suggested"))),
		listModule("b", listCell(named("2", "mine")))))
	if page, err = GetAll(ctx, c, 100, "CUR"); err != nil || listNames(page.Items) != "mine" || page.NextCursor != "" {
		t.Fatalf("fallback = %v err=%v", page, err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListsManagementPageTimeline?"), `{"count":100,"cursor":"CUR"}`)

	// A page without lists still hands its cursor on.
	fx.On("/ListsManagementPageTimeline?", fakex.BlcTimeline(
		listModule("list-to-follow-module-1", listCell(named("1", "suggested"))),
		fakex.BlcCursorEntry("cursor-bottom-1", "CUR2")))
	if page, err = GetAll(ctx, c, 100, ""); err != nil || page.Len() != 0 || page.NextCursor != "CUR2" {
		t.Fatalf("padding page = %v err=%v", page, err)
	}

	// A viewer shell plus an error is a failure, not "you own no lists".
	fx.On("/ListsManagementPageTimeline?", `{"data":{"viewer":{"list_management_timeline":{}}},
	 "errors":[{"code":214,"message":"BadRequest: DecodeException"}]}`)
	_, err = GetAll(ctx, c, 100, "")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 214 || !strings.Contains(apiErr.Message, "DecodeException") {
		t.Fatalf("want code 214, got %v", err)
	}
}

func TestGetListTweets(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	sub := func(id string) string {
		return `{"entryId":"list-conversation-1-tweet-` + id + `","item":{"itemContent":{"tweet_results":{"result":` +
			fakex.BlcTweetResult(id, "") + `}}}}`
	}
	fx.On("/ListLatestTweetsTimeline?", fakex.BlcTimeline(
		fakex.BlcTweetEntry("tweet-1", "1"),
		`{"entryId":"list-conversation-1","content":{"items":[`+sub("2")+`,`+sub("3")+`],
		 "metadata":{"conversationMetadata":{"allTweetIds":["2","3","4"]}}}}`,
		`{"entryId":"promoted-tweet-9","content":{}}`,
		fakex.BlcCursorEntry("cursor-top-1", "TOP"), fakex.BlcCursorEntry("cursor-bottom-1", "BOT")))

	l := newList(c, map[string]any{"id_str": "55", "name": "Gophers"})
	page, err := l.GetTweets(ctx, 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,2,3" || page.NextCursor != "BOT" {
		t.Fatalf("tweets = %s next=%q", blcTweetIDs(page.Items), page.NextCursor)
	}
	if page.Items[0].ConversationIDs != nil || strings.Join(page.Items[1].ConversationIDs, ",") != "2,3,4" ||
		strings.Join(page.Items[2].ConversationIDs, ",") != "2,3,4" {
		t.Errorf("conversation ids = %v / %v", page.Items[0].ConversationIDs, page.Items[1].ConversationIDs)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListLatestTweetsTimeline?"), `{"listId":"55","count":20,"cursor":"BOT"}`)

	// No timeline is an error on every page, the first or a later one.
	fx.On("/ListLatestTweetsTimeline?", `{"data":{"list":{}}}`)
	for _, cur := range []string{"", "BOT"} {
		if _, err = GetTweets(ctx, c, "0", 20, cur); err == nil || !strings.Contains(err.Error(), "invalid list id") {
			t.Fatalf("cursor %q: want an invalid list id error, got %v", cur, err)
		}
	}
	// A count of 0 sends twifork's default.
	fx.On("/ListLatestTweetsTimeline?", fakex.BlcTimeline(fakex.BlcTweetEntry("tweet-1", "1")))
	if _, err = GetTweets(ctx, c, "55", 0, ""); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListLatestTweetsTimeline?"), `{"listId":"55","count":20}`)
}

func TestListUsers(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	user := func(id string) string {
		return `{"entryId":"user-` + id + `","content":{"itemContent":{"user_results":{"result":{"rest_id":"` + id + `"}}}}}`
	}
	body := fakex.BlcTimeline(user("1"),
		`{"entryId":"user-2","content":{"itemContent":{"user_results":{}}}}`, // unresolved
		user("3"), fakex.BlcCursorEntry("cursor-bottom-1", "CUR"), fakex.BlcCursorEntry("cursor-top-1", "TOP"))
	fx.On("/ListMembers?", body)
	fx.On("/ListSubscribers?", body)

	page, err := GetMembers(ctx, c, "55", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].ID != "1" || page.Items[1].ID != "3" || page.NextCursor != "CUR" {
		t.Fatalf("members = %v next=%q", page.Items, page.NextCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/ListMembers?"), `{"listId":"55","count":20}`)

	// Next stays on the endpoint the walk started on.
	if page, err = GetSubscribers(ctx, c, "55", 20, ""); err != nil || page.Len() != 2 {
		t.Fatalf("subscribers = %v err=%v", page, err)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListSubscribers?"), `{"listId":"55","count":20,"cursor":"CUR"}`)
	if fx.Count("/ListMembers?") != 1 || fx.Count("/ListSubscribers?") != 2 {
		t.Errorf("requests: members=%d subscribers=%d", fx.Count("/ListMembers?"), fx.Count("/ListSubscribers?"))
	}

	// A promoted entry carries an advertiser result next to the user's.
	fx.On("/ListMembers?", fakex.BlcTimeline(`{"entryId":"user-7","content":{"itemContent":{
	 "promotedMetadata":{"advertiser_results":{"result":{"rest_id":"ad"}}},"user_results":{"result":{"rest_id":"7"}}}}}`))
	if page, err = GetMembers(ctx, c, "55", 0, ""); err != nil || page.Len() != 1 || page.Items[0].ID != "7" {
		t.Fatalf("decoy = %v err=%v", page, err)
	}
	fakex.BlcWantVars(t, fx.Last("/ListMembers?"), `{"listId":"55","count":20}`)

	// The last page has no bottom cursor.
	fx.On("/ListMembers?", fakex.BlcTimeline(user("1")))
	if page, err = GetMembers(ctx, c, "55", 20, ""); err != nil || page.Len() != 1 || page.NextCursor != "" {
		t.Fatalf("last page = %v err=%v", page, err)
	}
}

func TestSearchList(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("/SearchTimeline?", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Query["variables"], "CUR") {
			return 200, `{"data":{"timeline":{"instructions":[
			 {"type":"TimelineAddToModule","moduleItems":[` + listCell(`{"id_str":"3","name":"three"}`) + `]},
			 {"type":"TimelineAddEntries","entries":[` + fakex.BlcCursorEntry("cursor-bottom-1", "CUR2") + `]}]}}}`
		}
		return 200, fakex.BlcTimeline(
			listModule("list-search-0", listCell(`{"id_str":"1","name":"one"}`), listCell(`{"id_str":"9"}`),
				listCell(`{"id_str":"2","name":"two"}`)),
			fakex.BlcCursorEntry("cursor-bottom-1", "CUR"))
	})
	page, err := Search(ctx, c, "go", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if listNames(page.Items) != "one,two" || page.NextCursor != "CUR" {
		t.Fatalf("lists = %s next=%q", listNames(page.Items), page.NextCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/SearchTimeline?"),
		`{"rawQuery":"go","count":20,"querySource":"typed_query","product":"Lists","withGrokTranslatedBio":true}`)
	if page, err = page.Next(ctx); err != nil || listNames(page.Items) != "three" || page.NextCursor != "CUR2" {
		t.Fatalf("second page = %v err=%v", page, err)
	}
}
