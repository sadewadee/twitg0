package users

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

func TestRelationsMutations(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/i/api/1.1/", `{"id":7,"id_str":"7","screen_name":"bob","name":"Bob","followers_count":3}`)

	for path, do := range map[string]func(context.Context, *twitg0.Client, string) (*User, error){
		"friendships/create.json":  Follow,
		"friendships/destroy.json": Unfollow,
		"blocks/create.json":       Block,
		"blocks/destroy.json":      Unblock,
		"mutes/users/create.json":  Mute,
		"mutes/users/destroy.json": Unmute,
	} {
		u, err := do(ctx, c, "7")
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if u.ID != "7" || u.ScreenName != "bob" || u.FollowersCount != 3 {
			t.Errorf("%s: bad user %+v", path, u)
		}
		call := fx.Last("POST https://x.com/i/api/1.1/" + path)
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

	fx.On("blocks/create.json", `[]`)
	if _, err := Block(ctx, c, "7"); !errors.Is(err, twitg0.ErrTwitter) {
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
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/Followers?", relationsTimelineJSON)

	page, err := GetFollowers(ctx, c, "42", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.Items[0].ID != "1" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("bad page: %+v", page)
	}
	v := fx.Last("/Followers?").Query["variables"]
	if !strings.Contains(v, `"userId":"42"`) || !strings.Contains(v, `"count":1`) ||
		!strings.Contains(v, `"includePromotedContent":false`) || strings.Contains(v, "cursor") {
		t.Errorf("variables = %s", v)
	}

	// The surplus user is served from the buffer, then the cursor is used.
	page, err = page.Next(ctx)
	if err != nil || page.Len() != 1 || page.Items[0].ScreenName != "four" || fx.Count("/Followers?") != 1 {
		t.Fatalf("bad buffered page: %+v, %v", page, err)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if v = fx.Last("/Followers?").Query["variables"]; !strings.Contains(v, `"cursor":"BOTTOM"`) || !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("next variables = %s", v)
	}
}

func TestRelationsTimelineVariants(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	type lister func(context.Context, *twitg0.Client, string, int, string) (*twitg0.Result[*User], error)
	for match, list := range map[string]lister{
		"/BlueVerifiedFollowers?":    GetVerifiedFollowers,
		"/FollowersYouKnow?":         GetFollowersYouKnow,
		"/Following?":                GetFollowing,
		"/UserCreatorSubscriptions?": GetSubscriptions,
	} {
		fx.On(match, relationsTimelineJSON)
		page, err := list(ctx, c, "42", 20, "CUR")
		if err != nil || page.Len() != 2 {
			t.Fatalf("%s: %+v, %v", match, page, err)
		}
		if v := fx.Last(match).Query["variables"]; !strings.Contains(v, `"cursor":"CUR"`) {
			t.Errorf("%s: variables = %s", match, v)
		}
	}

	// Muted / blocked accounts are the viewer's own: no userId goes out.
	viewerJSON := strings.Replace(relationsTimelineJSON, `"user":{"result":{"__typename":"User",`, `"viewer":{"x":{`, 1)
	for match, list := range map[string]func(context.Context, *twitg0.Client, int, string) (*twitg0.Result[*User], error){
		"/MutedAccounts?":      GetMuted,
		"/BlockedAccountsAll?": GetBlocked,
	} {
		fx.On(match, viewerJSON)
		page, err := list(ctx, c, 20, "")
		if err != nil || page.Len() != 2 {
			t.Fatalf("%s: %+v, %v", match, page, err)
		}
		if v := fx.Last(match).Query["variables"]; strings.Contains(v, "userId") {
			t.Errorf("%s: variables = %s", match, v)
		}
	}

	fx.On("/Following?", `{"data":{"user":{"result":{"__typename":"UserUnavailable","message":"protected"}}}}`)
	_, err := GetFollowing(ctx, c, "42", 20, "")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrUserUnavailable) || apiErr.Message != "protected" {
		t.Fatalf("want ErrUserUnavailable, got %v", err)
	}

	fx.On("/Following?", `{"data":{"user":{}}}`)
	if page, err := GetFollowing(ctx, c, "42", 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty timeline: %+v, %v", page, err)
	}
}

func TestGetLatestFriends(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	if _, err := GetLatestFriends(ctx, c, "", "", 20, ""); err == nil {
		t.Fatal("want an error without user id and screen name")
	}
	fx.On("UserByScreenName", fakex.UserJSON)
	fx.On("/Following?", relationsTimelineJSON)
	page, err := GetLatestFriends(ctx, c, "", "gopher", 20, "")
	if err != nil || page.Len() != 2 {
		t.Fatalf("%+v, %v", page, err)
	}
	if v := fx.Last("/Following?").Query["variables"]; !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("variables = %s", v)
	}
	// The next page reuses the resolved id.
	if _, err = page.Next(ctx); err != nil || fx.Count("UserByScreenName") != 1 {
		t.Fatalf("next: %v after %d lookups", err, fx.Count("UserByScreenName"))
	}
}

func TestGetLatestFollowers(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("followers/list.json", `{"users":[{"id_str":"1","screen_name":"one"},{"id_str":"2","screen_name":"two"}],
	 "next_cursor":1789012345678901234,"next_cursor_str":"1789012345678901234","previous_cursor":0}`)
	page, err := GetLatestFollowers(ctx, c, "", "gopher", 200, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[1].ScreenName != "two" || page.NextCursor != "1789012345678901234" || page.PreviousCursor != "" {
		t.Fatalf("bad page: %+v", page)
	}
	q := fx.Last("followers/list.json").Query
	if q["screen_name"] != "gopher" || q["count"] != "200" || q["user_id"] != "" || q["cursor"] != "" {
		t.Errorf("query = %v", q)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if q = fx.Last("followers/list.json").Query; q["cursor"] != "1789012345678901234" || q["screen_name"] != "gopher" {
		t.Errorf("next query = %v", q)
	}
}

func TestFriendshipIDs(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	body := `{"ids":[1234567890123456789,2,3],"next_cursor":0,"previous_cursor":-55}`
	fx.On("followers/ids.json", body)
	fx.On("friends/ids.json", body)

	page, err := GetFollowerIDs(ctx, c, "42", "ignored", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// Ids are 64-bit: they must survive as exact decimal strings.
	if page.Len() != 2 || page.Items[0] != "1234567890123456789" || page.NextCursor != "" || page.PreviousCursor != "-55" {
		t.Fatalf("bad page: %+v", page)
	}
	if q := fx.Last("followers/ids.json").Query; q["user_id"] != "42" || q["screen_name"] != "" || q["count"] != "2" {
		t.Errorf("query = %v", q)
	}
	if rest, err := page.Next(ctx); err != nil || rest.Len() != 1 || rest.Items[0] != "3" {
		t.Fatalf("bad buffered page: %+v, %v", rest, err)
	}
	if _, err = page.Previous(ctx); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("followers/ids.json").Query; q["cursor"] != "-55" {
		t.Errorf("previous query = %v", q)
	}

	if page, err = GetFriendIDs(ctx, c, "", "gopher", 5000, "9"); err != nil || page.Len() != 3 {
		t.Fatalf("%+v, %v", page, err)
	}
	if q := fx.Last("friends/ids.json").Query; q["screen_name"] != "gopher" || q["cursor"] != "9" {
		t.Errorf("query = %v", q)
	}
}

// A promoted entry carries promotedMetadata.advertiser_results.result next to
// user_results.result; the user must win, and a count of 0 sends the default.
func TestRelationsTimelineDecoy(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/Followers?", `{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"entries":[
	 {"entryId":"user-5","content":{"itemContent":{
	  "promotedMetadata":{"advertiser_results":{"result":{"rest_id":"ad","__typename":"User"}}},
	  "user_results":{"result":{"__typename":"User","rest_id":"5"}}}}}]}]}}}}}}`)
	page, err := GetFollowers(ctx, c, "42", 0, "")
	if err != nil || page.Len() != 1 || page.Items[0].ID != "5" {
		t.Fatalf("decoy: %+v, %v", page, err)
	}
	if v := fx.Last("/Followers?").Query["variables"]; !strings.Contains(v, `"count":20`) {
		t.Errorf("variables = %s", v)
	}
}

// A count of 0 sends the Python default for every call: 200 for the latest
// lists, 5000 for the id lists.
func TestRelationsDefaultCounts(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("followers/list.json", `{"users":[],"next_cursor":0,"previous_cursor":0}`)
	fx.On("followers/ids.json", `{"ids":[],"next_cursor":0,"previous_cursor":0}`)
	fx.On("friends/ids.json", `{"ids":[],"next_cursor":0,"previous_cursor":0}`)
	fx.On("/Following?", relationsTimelineJSON)
	if _, err := GetLatestFollowers(ctx, c, "1", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("followers/list.json").Query; q["count"] != "200" {
		t.Errorf("latest followers query = %v", q)
	}
	if _, err := GetFollowerIDs(ctx, c, "1", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("followers/ids.json").Query; q["count"] != "5000" {
		t.Errorf("follower ids query = %v", q)
	}
	if _, err := GetFriendIDs(ctx, c, "1", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("friends/ids.json").Query; q["count"] != "5000" {
		t.Errorf("friend ids query = %v", q)
	}
	if _, err := GetLatestFriends(ctx, c, "42", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/Following?").Query["variables"]; !strings.Contains(v, `"count":200`) {
		t.Errorf("latest friends variables = %s", v)
	}
}
