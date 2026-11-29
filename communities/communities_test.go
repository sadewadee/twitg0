package communities

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/tweets"
)

// communityJSON is a community as CommunityQuery returns it; the creator
// comes in the summary shape, with a base64 global id ("User:123").
const communityJSON = `{"__typename":"Community","rest_id":"77","name":"Gophers","description":"go people",
 "member_count":1200,"is_nsfw":false,"is_member":true,"role":"Member","join_policy":"Open",
 "invites_policy":"MemberInvitesAllowed","created_at":1639601330717,"is_pinned":true,
 "default_banner_media":{"media_info":{"original_img_url":"banner.png"}},
 "members_facepile_results":[
  {"result":{"avatar":{"image_url":"a.png"}}},
  {"result":{"legacy":{"profile_image_url_https":"b.png"}}},
  {"result":{}}],
 "creator_results":{"result":{"id":"VXNlcjoxMjM=","core":{"screen_name":"creator"},"verification":{"verified":true}}},
 "admin_results":{"result":{"rest_id":"5","core":{"screen_name":"admin"}}},
 "rules":[{"rest_id":"r1","name":"Be kind"},{"rest_id":"r2","name":"No spam"}]}`

func communityMemberItem(result string) string { return `{"result":` + result + `}` }

func TestGetCommunity(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.On("/CommunityQuery?", `{"data":{"communityResults":{"result":`+communityJSON+`}}}`)
	cm, err := Get(ctx, c, "77")
	if err != nil {
		t.Fatal(err)
	}
	if cm.ID != "77" || cm.Name != "Gophers" || cm.Description != "go people" || cm.MemberCount != 1200 || cm.IsNSFW ||
		!cm.IsMember || cm.Role != "Member" || cm.JoinPolicy != "Open" || cm.InvitesPolicy != "MemberInvitesAllowed" ||
		cm.CreatedAt != 1639601330717 || !cm.IsPinned || cm.Banner["original_img_url"] != "banner.png" {
		t.Fatalf("bad community: %+v", cm)
	}
	if strings.Join(cm.MembersFacepile, ",") != "a.png,b.png," {
		t.Errorf("facepile = %v", cm.MembersFacepile)
	}
	if cm.Creator == nil || cm.Creator.ID != "123" || cm.Creator.ScreenName != "creator" || !cm.Creator.Verified || cm.Creator.User != nil {
		t.Errorf("creator = %+v", cm.Creator)
	}
	if cm.Admin == nil || cm.Admin.ID != "5" || cm.Admin.ScreenName != "admin" {
		t.Errorf("admin = %+v", cm.Admin)
	}
	if len(cm.Rules) != 2 || cm.Rules[1] != (CommunityRule{ID: "r2", Name: "No spam"}) {
		t.Errorf("rules = %v", cm.Rules)
	}
	if cm.String() != `<Community id="77">` {
		t.Errorf("String() = %s", cm)
	}
	call := fx.Last("/CommunityQuery?")
	fakex.BlcWantVars(t, call, `{"communityId":"77"}`)
	if !strings.Contains(call.Query["features"], `"c9s_list_members_action_api_enabled":false`) {
		t.Errorf("features = %s", call.Query["features"])
	}

	// A creator shipped as a full user, and the bare minimum of a community.
	fx.On("/CommunityQuery?", `{"data":{"communityResults":{"result":{"rest_id":"77",
	 "creator_results":{"result":{"rest_id":"123","core":{"screen_name":"creator"},"legacy":{"verified":true}}}}}}}`)
	if err = cm.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if cm.Creator == nil || cm.Creator.ID != "123" || cm.Creator.ScreenName != "creator" || !cm.Creator.Verified ||
		cm.Creator.User == nil || cm.Creator.User.ID != "123" {
		t.Errorf("creator = %+v", cm.Creator)
	}
	if cm.Name != "" || cm.Admin != nil || cm.Rules != nil || cm.MembersFacepile != nil || cm.Banner != nil {
		t.Errorf("minimal community: %+v", cm)
	}

	// An unknown id is answered with an empty result.
	for _, body := range []string{`{"data":{"communityResults":{"result":{}}}}`, `{"data":{}}`} {
		fx.On("/CommunityQuery?", body)
		if _, err = Get(ctx, c, "0"); !errors.Is(err, twitg0.ErrNotFound) {
			t.Fatalf("%s: want ErrNotFound, got %v", body, err)
		}
	}
}

func TestSearchCommunity(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("/CommunitiesSearchQuery?", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Query["variables"], "CUR") {
			return 200, `{"data":{"communities_search_slice":{"items_results":[{"result":{"rest_id":"3","name":"three"}}],"slice_info":{}}}}`
		}
		return 200, `{"data":{"communities_search_slice":{"items_results":[
		 {"result":{"rest_id":"1","name":"one"}},{},{"result":{}},{"result":{"rest_id":"2","name":"two"}}],
		 "slice_info":{"next_cursor":"CUR"}}}}`
	})
	page, err := Search(ctx, c, "go", "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].Name != "one" || page.Items[1].ID != "2" || page.NextCursor != "CUR" {
		t.Fatalf("communities = %v next=%q", page.Items, page.NextCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunitiesSearchQuery?"), `{"query":"go"}`)
	if page, err = page.Next(ctx); err != nil || page.Len() != 1 || page.Items[0].Name != "three" || page.NextCursor != "" {
		t.Fatalf("second page = %v err=%v", page, err)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunitiesSearchQuery?"), `{"query":"go","cursor":"CUR"}`)
}

func TestGetCommunityTweets(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	cm := newCommunity(c, map[string]any{"rest_id": "77"})

	fx.On("/CommunityTweetsTimeline?", fakex.BlcTimeline(
		fakex.BlcTweetEntry("tweet-1", "1"),
		`{"entryId":"who-to-follow-1","content":{"itemContent":{"tweet_results":{"result":`+fakex.BlcTweetResult("8", "")+`}}}}`,
		fakex.BlcTweetEntry("tweet-2", "2"),
		fakex.BlcCursorEntry("cursor-top-1", "TOP"), fakex.BlcCursorEntry("cursor-bottom-1", "BOT")))
	page, err := cm.GetTweets(ctx, CommunityTweetsLatest, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,2" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("tweets = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunityTweetsTimeline?"),
		`{"communityId":"77","count":40,"withCommunity":true,"rankingMode":"Recency"}`)
	if _, err = GetTweets(ctx, c, "77", CommunityTweetsTop, 40, "BOT"); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunityTweetsTimeline?"),
		`{"communityId":"77","count":40,"withCommunity":true,"rankingMode":"Relevance","cursor":"BOT"}`)

	// The media tab is a grid module: whole on the first page, appended to
	// on the following ones.
	grid := func(id string) string {
		return `{"entryId":"communities-grid-0-tweet-` + id + `","item":{"itemContent":{"tweet_results":{"result":` +
			fakex.BlcTweetResult(id, "") + `}}}}`
	}
	fx.OnFunc("/CommunityMediaTimeline?", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Query["variables"], "BOT") {
			return 200, `{"data":{"timeline":{"instructions":[
			 {"type":"TimelineAddToModule","moduleItems":[` + grid("5") + `]},
			 {"type":"TimelineAddEntries","entries":[` + fakex.BlcCursorEntry("cursor-top-1", "TOP2") + `,` +
				fakex.BlcCursorEntry("cursor-bottom-1", "BOT2") + `]}]}}}`
		}
		return 200, fakex.BlcTimeline(
			`{"entryId":"communities-grid-0","content":{"items":[`+grid("3")+`,`+grid("4")+`]}}`,
			fakex.BlcCursorEntry("cursor-top-1", "TOP"), fakex.BlcCursorEntry("cursor-bottom-1", "BOT"))
	})
	if page, err = cm.GetTweets(ctx, CommunityTweetsMedia, 40, ""); err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "3,4" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("media = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunityMediaTimeline?"), `{"communityId":"77","count":40,"withCommunity":true}`)
	if page, err = page.Next(ctx); err != nil || blcTweetIDs(page.Items) != "5" || page.NextCursor != "BOT2" {
		t.Fatalf("media page 2 = %v err=%v", page, err)
	}

	before := len(fx.Calls())
	if _, err = GetTweets(ctx, c, "77", "Newest", 40, ""); err == nil || len(fx.Calls()) != before {
		t.Fatalf("an invalid tweet type must fail before any request, got %v", err)
	}
}

func TestGetCommunitiesTimeline(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	community := `,"community_results":{"result":{"__typename":"Community","id_str":"77","name":"Gophers"}}`
	entry := func(id, result string) string {
		return `{"entryId":"tweet-` + id + `","content":{"itemContent":{"tweet_results":{"result":` + result + `}}}}`
	}
	fx.On("/CommunitiesMainPageTimeline?", fakex.BlcTimeline(
		entry("1", fakex.BlcTweetResult("1", community)),
		entry("2", fakex.BlcTweetResult("2", "")), // promoted: no community
		entry("3", `{"__typename":"TweetWithVisibilityResults","tweet":`+fakex.BlcTweetResult("3", community)+`}`),
		`{"entryId":"tweet-4","content":{"itemContent":{}}}`,
		fakex.BlcCursorEntry("cursor-top-1", "TOP"), fakex.BlcCursorEntry("cursor-bottom-1", "BOT")))

	page, err := GetTimeline(ctx, c, 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,3" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("tweets = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	for _, tw := range page.Items {
		if cm := FromTweet(c, tw); cm == nil || cm.ID != "77" || cm.Name != "Gophers" {
			t.Errorf("tweet %s: community = %+v", tw.ID, cm)
		}
	}
	if _, err = page.Previous(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunitiesMainPageTimeline?"), `{"count":20,"withCommunity":true,"cursor":"TOP"}`)

	if tw := tweets.Parse(c, map[string]any{"rest_id": "1"}, nil); FromTweet(c, tw) != nil {
		t.Error("a tweet outside a community has no Community")
	}
}

func TestCommunityMembership(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	cm := newCommunity(c, map[string]any{"rest_id": "77"})

	fx.On("/JoinCommunity", `{"data":{"community_join":{"id_str":"77","name":"Gophers","is_member":true}}}`)
	joined, err := cm.Join(ctx)
	if err != nil || joined.ID != "77" || !joined.IsMember {
		t.Fatalf("joined %+v err=%v", joined, err)
	}
	call := fx.Last("/JoinCommunity")
	fakex.BlcWantVars(t, call, `{"communityId":"77"}`)
	if !strings.Contains(call.Body, `"features":{`) {
		t.Errorf("no features in %s", call.Body)
	}

	fx.On("/LeaveCommunity", `{"data":{"community_leave":{"id_str":"77","name":"Gophers","is_member":false}}}`)
	left, err := cm.Leave(ctx)
	if err != nil || left.ID != "77" || left.IsMember {
		t.Fatalf("left %+v err=%v", left, err)
	}
	fakex.BlcWantVars(t, fx.Last("/LeaveCommunity"), `{"communityId":"77"}`)

	fx.On("/RequestToJoinCommunity", `{"data":{"community_request_join":{"result":{"id_str":"77","name":"Gophers"}}}}`)
	requested, err := cm.RequestToJoin(ctx, "because")
	if err != nil || requested.ID != "77" {
		t.Fatalf("requested %+v err=%v", requested, err)
	}
	fakex.BlcWantVars(t, fx.Last("/RequestToJoinCommunity"), `{"communityId":"77","answer":"because"}`)
	if _, err = RequestToJoin(ctx, c, "77", ""); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/RequestToJoinCommunity"), `{"communityId":"77","answer":""}`)

	fx.On("/JoinCommunity", `{"errors":[{"message":"community is closed"}],"data":{"community_join":null}}`)
	if _, err = cm.Join(ctx); !errors.Is(err, twitg0.ErrTwitter) || !strings.Contains(err.Error(), "community is closed") {
		t.Fatalf("want the body error, got %v", err)
	}
	fx.On("/LeaveCommunity", `{"data":{}}`)
	if _, err = cm.Leave(ctx); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestCommunityMembers(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	cm := newCommunity(c, map[string]any{"rest_id": "77"})

	typed := `{"__typename":"User","rest_id":"1","community_role":"Admin","is_blue_verified":true,
	 "core":{"name":"Typed","screen_name":"typed"},"avatar":{"image_url":"typed.png"},
	 "privacy":{"protected":true},"verification":{"verified":false},
	 "relationship_perspectives":{"following":true,"followed_by":false,"blocking":false},
	 "legacy":{"verified":true,"followed_by":true,"follow_request_sent":true}}`
	legacy := `{"__typename":"User","rest_id":"2","community_role":"Member","super_following":true,
	 "legacy":{"name":"Legacy","screen_name":"legacy","profile_image_url_https":"legacy.png",
	  "protected":false,"following":false,"followed_by":true,"blocking":true,"verified":true}}`
	body := `{"data":{"communityResults":{"result":{"members_slice":{"items_results":[` +
		communityMemberItem(typed) + `,` + communityMemberItem(legacy) + `,{},` +
		communityMemberItem(`{"__typename":"UserUnavailable","rest_id":"3"}`) + `,` +
		communityMemberItem(`{"__typename":"User"}`) + `],"slice_info":{"next_cursor":"CUR"}}}}}}`
	fx.On("/membersSliceTimeline_Query?", body)
	fx.On("/moderatorsSliceTimeline_Query?", body)

	page, err := cm.GetMembers(ctx, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.NextCursor != "CUR" {
		t.Fatalf("members = %v next=%q", page.Items, page.NextCursor)
	}
	m := page.Items[0]
	if m.ID != "1" || m.Name != "Typed" || m.ScreenName != "typed" || m.ProfileImageURL != "typed.png" ||
		m.CommunityRole != "Admin" || !m.IsBlueVerified || !m.Protected || !m.Following ||
		m.Verified || m.FollowedBy || m.Blocking || !m.FollowRequestSent {
		t.Errorf("typed member: %+v", m)
	}
	if m.String() != `<CommunityMember id="1">` {
		t.Errorf("String() = %s", m)
	}
	call := fx.Last("/membersSliceTimeline_Query?")
	fakex.BlcWantVars(t, call, `{"communityId":"77","count":1}`)
	if call.Query["features"] != `{"responsive_web_graphql_timeline_navigation_enabled":true}` {
		t.Errorf("features = %s", call.Query["features"])
	}
	// The second member was buffered, not dropped.
	if page, err = page.Next(ctx); err != nil || page.Len() != 1 || fx.Count("/membersSliceTimeline_Query?") != 1 {
		t.Fatalf("overflow = %v err=%v", page, err)
	}
	m = page.Items[0]
	if m.ID != "2" || m.Name != "Legacy" || m.ScreenName != "legacy" || m.ProfileImageURL != "legacy.png" ||
		m.CommunityRole != "Member" || !m.SuperFollowing || m.Protected || m.Following ||
		!m.FollowedBy || !m.Blocking || !m.Verified {
		t.Errorf("legacy member: %+v", m)
	}

	// Next stays on the endpoint the walk started on.
	if page, err = cm.GetModerators(ctx, 20, ""); err != nil || page.Len() != 2 {
		t.Fatalf("moderators = %v err=%v", page, err)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/moderatorsSliceTimeline_Query?"), `{"communityId":"77","count":20,"cursor":"CUR"}`)
	if fx.Count("/membersSliceTimeline_Query?") != 1 {
		t.Errorf("the moderators walk hit the members endpoint")
	}
}

func TestSearchCommunityTweet(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	cm := newCommunity(c, map[string]any{"rest_id": "77"})

	fx.On("/CommunityTweetSearchModuleQuery?", fakex.BlcTimeline(
		fakex.BlcTweetEntry("tweet-1", "1"), fakex.BlcTweetEntry("tweet-2", "2"),
		fakex.BlcCursorEntry("cursor-top-1", "TOP"), fakex.BlcCursorEntry("cursor-bottom-1", "BOT")))
	page, err := cm.SearchTweet(ctx, "generics", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,2" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("tweets = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/CommunityTweetSearchModuleQuery?"), `{"count":20,"query":"generics","communityId":"77",
	 "includePromotedContent":false,"withBirdwatchNotes":true,"withVoice":false,"isListMemberTargetUserId":"0",
	 "withCommunity":false,"withSafetyModeUserFields":true,"cursor":"BOT"}`)
}

// The community is read by path: a decoy `result` before communityResults
// must not be taken for it.
func TestGetCommunityDecoy(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/CommunityQuery?", `{"data":{"aaa":{"result":{"rest_id":"decoy","name":"x"}},"communityResults":{"result":`+communityJSON+`}}}`)
	cm, err := Get(context.Background(), c, "77")
	if err != nil || cm.ID != "77" {
		t.Fatalf("got %v, %v", cm, err)
	}
}

// Lookups twifork raises NotFound for are ErrNotFound, with or without an
// errors array in the answer.
func TestCommunityNotFound(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/CommunityQuery?", `{"errors":[{"message":"boom"}],"data":{}}`)
	if _, err := Get(ctx, c, "1"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Errorf("Get: want ErrNotFound, got %v", err)
	}
	fx.On("/RequestToJoinCommunity", `{"data":{}}`)
	if _, err := RequestToJoin(ctx, c, "1", ""); !errors.Is(err, twitg0.ErrNotFound) {
		t.Errorf("RequestToJoin: want ErrNotFound, got %v", err)
	}
	fx.On("/JoinCommunity", `{"data":{"community_join":{}}}`)
	if _, err := Join(ctx, c, "1"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Errorf("Join: want ErrNotFound, got %v", err)
	}
}

// A count of 0 sends the default of the call: 40 for the tabs, 20 for the
// rest.
func TestCommunityDefaultCounts(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/CommunityTweetsTimeline?", fakex.BlcTimeline(fakex.BlcTweetEntry("tweet-1", "1")))
	fx.On("/CommunitiesMainPageTimeline?", fakex.BlcTimeline(fakex.BlcTweetEntry("tweet-1", "1")))
	fx.On("/CommunityTweetSearchModuleQuery?", fakex.BlcTimeline(fakex.BlcTweetEntry("tweet-1", "1")))
	if _, err := GetTweets(ctx, c, "77", CommunityTweetsLatest, 0, ""); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/CommunityTweetsTimeline?").Query["variables"]; !strings.Contains(v, `"count":40`) {
		t.Errorf("tweets variables = %s", v)
	}
	if _, err := GetTimeline(ctx, c, 0, ""); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/CommunitiesMainPageTimeline?").Query["variables"]; !strings.Contains(v, `"count":20`) {
		t.Errorf("timeline variables = %s", v)
	}
	if _, err := SearchTweets(ctx, c, "77", "q", 0, ""); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/CommunityTweetSearchModuleQuery?").Query["variables"]; !strings.Contains(v, `"count":20`) {
		t.Errorf("search variables = %s", v)
	}
}
