package twitg0

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestRelationsMutations(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/i/api/1.1/", `{"id":7,"id_str":"7","screen_name":"bob","name":"Bob","followers_count":3}`)

	for path, do := range map[string]func(context.Context, string) (*User, error){
		"friendships/create.json":  c.FollowUser,
		"friendships/destroy.json": c.UnfollowUser,
		"blocks/create.json":       c.BlockUser,
		"blocks/destroy.json":      c.UnblockUser,
		"mutes/users/create.json":  c.MuteUser,
		"mutes/users/destroy.json": c.UnmuteUser,
	} {
		u, err := do(ctx, "7")
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if u.ID != "7" || u.ScreenName != "bob" || u.FollowersCount != 3 {
			t.Errorf("%s: bad user %+v", path, u)
		}
		call := fx.last("POST https://x.com/i/api/1.1/" + path)
		form, err := url.ParseQuery(call.Body)
		if err != nil || form.Get("user_id") != "7" {
			t.Errorf("%s: body = %q", path, call.Body)
		}
		if got := call.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
			t.Errorf("%s: content type = %q", path, got)
		}
		// Only the friendship endpoints take the include_* flags.
		wantFields := 1
		if strings.HasPrefix(path, "friendships") {
			wantFields = 13
			if form.Get("skip_status") != "1" || form.Get("include_can_dm") != "1" {
				t.Errorf("%s: form = %v", path, form)
			}
		}
		if len(form) != wantFields {
			t.Errorf("%s: %d form fields, want %d: %v", path, len(form), wantFields, form)
		}
	}

	fx.on("blocks/create.json", `[]`)
	if _, err := c.BlockUser(ctx, "7"); !errors.Is(err, ErrTwitter) {
		t.Fatalf("want ErrTwitter for a non-object answer, got %v", err)
	}
}

const relationsTimelineJSON = `{"data":{"user":{"result":{"__typename":"User","timeline":{"timeline":{"instructions":[
 {"type":"TimelineClearCache"},
 {"type":"TimelineAddEntries","entries":[
  {"entryId":"user-1","content":{"itemContent":{"itemType":"TimelineUser","user_results":{"result":{"__typename":"User","rest_id":"1","core":{"screen_name":"one"}}}}}},
  {"entryId":"user-2","content":{"itemContent":{"itemType":"TimelineUser","user_results":{}}}},
  {"entryId":"user-3","content":{"itemContent":{"itemType":"TimelineUser","user_results":{"result":{"__typename":"UserUnavailable"}}}}},
  {"entryId":"user-4","content":{"itemContent":{"itemType":"TimelineUser","user_results":{"result":{"__typename":"User","rest_id":"4","core":{"screen_name":"four"}}}}}},
  {"entryId":"cursor-bottom-9","content":{"value":"BOTTOM"}},
  {"entryId":"cursor-top-9","content":{"value":"TOP"}}
 ]}]}}}}}}`

func TestRelationsTimeline(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/Followers?", relationsTimelineJSON)

	page, err := c.GetUserFollowers(ctx, "42", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.Items[0].ID != "1" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("bad page: %+v", page)
	}
	v := fx.last("/Followers?").Query["variables"]
	if !strings.Contains(v, `"userId":"42"`) || !strings.Contains(v, `"count":1`) ||
		!strings.Contains(v, `"includePromotedContent":false`) || strings.Contains(v, "cursor") {
		t.Errorf("variables = %s", v)
	}

	// The surplus user is served from the buffer, then the cursor is used.
	page, err = page.Next(ctx)
	if err != nil || page.Len() != 1 || page.Items[0].ScreenName != "four" || fx.count("/Followers?") != 1 {
		t.Fatalf("bad buffered page: %+v, %v", page, err)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if v = fx.last("/Followers?").Query["variables"]; !strings.Contains(v, `"cursor":"BOTTOM"`) || !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("next variables = %s", v)
	}
}

func TestRelationsTimelineVariants(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	type lister func(context.Context, string, int, string) (*Result[*User], error)
	for match, list := range map[string]lister{
		"/BlueVerifiedFollowers?":    c.GetUserVerifiedFollowers,
		"/FollowersYouKnow?":         c.GetUserFollowersYouKnow,
		"/Following?":                c.GetUserFollowing,
		"/UserCreatorSubscriptions?": c.GetUserSubscriptions,
	} {
		fx.on(match, relationsTimelineJSON)
		page, err := list(ctx, "42", 20, "CUR")
		if err != nil || page.Len() != 2 {
			t.Fatalf("%s: %+v, %v", match, page, err)
		}
		if v := fx.last(match).Query["variables"]; !strings.Contains(v, `"cursor":"CUR"`) {
			t.Errorf("%s: variables = %s", match, v)
		}
	}

	// Muted / blocked accounts are the viewer's own: no userId goes out.
	viewerJSON := strings.Replace(relationsTimelineJSON, `"user":{"result":{"__typename":"User",`, `"viewer":{"x":{`, 1)
	for match, list := range map[string]func(context.Context, int, string) (*Result[*User], error){
		"/MutedAccounts?":      c.GetMutedUsers,
		"/BlockedAccountsAll?": c.GetBlockedUsers,
	} {
		fx.on(match, viewerJSON)
		page, err := list(ctx, 20, "")
		if err != nil || page.Len() != 2 {
			t.Fatalf("%s: %+v, %v", match, page, err)
		}
		if v := fx.last(match).Query["variables"]; strings.Contains(v, "userId") {
			t.Errorf("%s: variables = %s", match, v)
		}
	}

	fx.on("/Following?", `{"data":{"user":{"result":{"__typename":"UserUnavailable","message":"protected"}}}}`)
	_, err := c.GetUserFollowing(ctx, "42", 20, "")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, ErrUserUnavailable) || apiErr.Message != "protected" {
		t.Fatalf("want ErrUserUnavailable, got %v", err)
	}

	fx.on("/Following?", `{"data":{"user":{}}}`)
	if page, err := c.GetUserFollowing(ctx, "42", 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty timeline: %+v, %v", page, err)
	}
}

func TestGetLatestFriends(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	if _, err := c.GetLatestFriends(ctx, "", "", 20, ""); err == nil {
		t.Fatal("want an error without user id and screen name")
	}
	fx.on("UserByScreenName", userJSON)
	fx.on("/Following?", relationsTimelineJSON)
	page, err := c.GetLatestFriends(ctx, "", "gopher", 20, "")
	if err != nil || page.Len() != 2 {
		t.Fatalf("%+v, %v", page, err)
	}
	if v := fx.last("/Following?").Query["variables"]; !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("variables = %s", v)
	}
	// The next page reuses the resolved id.
	if _, err = page.Next(ctx); err != nil || fx.count("UserByScreenName") != 1 {
		t.Fatalf("next: %v after %d lookups", err, fx.count("UserByScreenName"))
	}
}

func TestGetLatestFollowers(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("followers/list.json", `{"users":[{"id_str":"1","screen_name":"one"},{"id_str":"2","screen_name":"two"}],
	 "next_cursor":1789012345678901234,"next_cursor_str":"1789012345678901234","previous_cursor":0}`)
	page, err := c.GetLatestFollowers(ctx, "", "gopher", 200, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[1].ScreenName != "two" || page.NextCursor != "1789012345678901234" || page.PreviousCursor != "" {
		t.Fatalf("bad page: %+v", page)
	}
	q := fx.last("followers/list.json").Query
	if q["screen_name"] != "gopher" || q["count"] != "200" || q["user_id"] != "" || q["cursor"] != "" {
		t.Errorf("query = %v", q)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if q = fx.last("followers/list.json").Query; q["cursor"] != "1789012345678901234" || q["screen_name"] != "gopher" {
		t.Errorf("next query = %v", q)
	}
}

func TestFriendshipIDs(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	body := `{"ids":[1234567890123456789,2,3],"next_cursor":0,"previous_cursor":-55}`
	fx.on("followers/ids.json", body)
	fx.on("friends/ids.json", body)

	page, err := c.GetFollowersIDs(ctx, "42", "ignored", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// Ids are 64-bit: they must survive as exact decimal strings.
	if page.Len() != 2 || page.Items[0] != "1234567890123456789" || page.NextCursor != "" || page.PreviousCursor != "-55" {
		t.Fatalf("bad page: %+v", page)
	}
	if q := fx.last("followers/ids.json").Query; q["user_id"] != "42" || q["screen_name"] != "" || q["count"] != "2" {
		t.Errorf("query = %v", q)
	}
	if rest, err := page.Next(ctx); err != nil || rest.Len() != 1 || rest.Items[0] != "3" {
		t.Fatalf("bad buffered page: %+v, %v", rest, err)
	}
	if _, err = page.Previous(ctx); err != nil {
		t.Fatal(err)
	}
	if q := fx.last("followers/ids.json").Query; q["cursor"] != "-55" {
		t.Errorf("previous query = %v", q)
	}

	if page, err = c.GetFriendsIDs(ctx, "", "gopher", 5000, "9"); err != nil || page.Len() != 3 {
		t.Fatalf("%+v, %v", page, err)
	}
	if q := fx.last("friends/ids.json").Query; q["screen_name"] != "gopher" || q["cursor"] != "9" {
		t.Errorf("query = %v", q)
	}
}

func TestGetUserLists(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/CombinedLists?", `{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[
	 {"entryId":"list-10","content":{"itemContent":{"itemType":"TimelineTwitterList","list":{"id_str":"10","name":"Gophers","member_count":3}}}},
	 {"entryId":"list-11","content":{"itemContent":{"itemType":"TimelineTwitterList","list":{"id_str":"11"}}}},
	 {"entryId":"list-12","content":{"itemContent":{"itemType":"TimelineTwitterList"}}},
	 {"entryId":"cursor-bottom-1","content":{"value":"LB"}}
	]}]}}}}}}`)
	page, err := c.GetUserLists(ctx, "42", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.Items[0].ID != "10" || page.Items[0].Name != "Gophers" || page.NextCursor != "LB" ||
		getInt(page.Items[0].Raw, "member_count") != 3 {
		t.Fatalf("bad page: %+v", page)
	}
	if v := fx.last("/CombinedLists?").Query["variables"]; !strings.Contains(v, `"userId":"42"`) || !strings.Contains(v, `"count":100`) {
		t.Errorf("variables = %s", v)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if v := fx.last("/CombinedLists?").Query["variables"]; !strings.Contains(v, `"cursor":"LB"`) {
		t.Errorf("next variables = %s", v)
	}
}

// A promoted entry carries promotedMetadata.advertiser_results.result next to
// user_results.result; the user must win whatever order the keys come in, and
// a count of 0 sends the default.
func TestRelationsTimelineDecoy(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/Followers?", `{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"entries":[
	 {"entryId":"user-5","content":{"itemContent":{
	  "promotedMetadata":{"advertiser_results":{"result":{"rest_id":"ad","__typename":"User"}}},
	  "user_results":{"result":{"__typename":"User","rest_id":"5"}}}}}]}]}}}}}}`)
	page, err := c.GetUserFollowers(ctx, "42", 0, "")
	if err != nil || page.Len() != 1 || page.Items[0].ID != "5" {
		t.Fatalf("decoy: %+v, %v", page, err)
	}
	if v := fx.last("/Followers?").Query["variables"]; !strings.Contains(v, `"count":20`) {
		t.Errorf("variables = %s", v)
	}
}
