package timelines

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

func timelineUserJSON(instructions ...string) string {
	return `{"data":{"user":{"result":{"__typename":"User","timeline":{"timeline":{"instructions":[` +
		strings.Join(instructions, ",") + `]}}}}}}`
}

func timelineAddEntriesJSON(entries ...string) string {
	return `{"type":"TimelineAddEntries","entries":[` + strings.Join(entries, ",") + `]}`
}

func timelineVisibilityItemContentJSON(id, userID string) string {
	return `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetWithVisibilityResults","tweet":` +
		fakex.TweetReadResultJSON(id, userID) + `}}}`
}

// timelineBody decodes the JSON body of a GraphQL POST.
func timelineBody(t *testing.T, call fakex.Call) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(call.Body), &v); err != nil {
		t.Fatalf("body %q: %v", call.Body, err)
	}
	return v
}

func TestGetUserTweetsTab(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	pin := `{"type":"TimelinePinEntry","entry":` + fakex.TweetReadEntryJSON("tweet-100", fakex.TweetReadItemContentJSON("100", "U", "Tweet")) + `}`
	fx.OnFunc("/UserTweets?", func(call fakex.Call) (int, string) {
		if fakex.TweetReadVars(t, call)["cursor"] == "BOTTOM" {
			return 200, timelineUserJSON(pin, timelineAddEntriesJSON(
				fakex.TweetReadEntryJSON("tweet-6", fakex.TweetReadItemContentJSON("6", "U", "Tweet")),
				fakex.TweetReadCursorJSON("cursor-top-1", "TOP2"),
				fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		return 200, timelineUserJSON(`{"type":"TimelineClearCache"}`, pin, timelineAddEntriesJSON(
			fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "U", "Tweet")),
			fakex.TweetReadModuleJSON("profile-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["2","3"]}}`,
				fakex.TweetReadModuleItemJSON("profile-conversation-a-tweet-2", fakex.TweetReadItemContentJSON("2", "U", "SelfThread")),
				fakex.TweetReadModuleItemJSON("profile-conversation-a-tweet-3", fakex.TweetReadItemContentJSON("3", "U", "SelfThread"))),
			// The pinned tweet heading a module arrives a second time.
			fakex.TweetReadModuleJSON("profile-conversation-b", "",
				fakex.TweetReadModuleItemJSON("profile-conversation-b-tweet-100", fakex.TweetReadItemContentJSON("100", "U", "SelfThread")),
				fakex.TweetReadModuleItemJSON("profile-conversation-b-tweet-101", fakex.TweetReadItemContentJSON("101", "U", "SelfThread"))),
			fakex.TweetReadEntryJSON("promoted-tweet-9", fakex.TweetReadItemContentJSON("9", "AD", "Tweet")),
			fakex.TweetReadModuleJSON("who-to-follow-1", "", fakex.TweetReadModuleItemJSON("who-to-follow-1-user-7", `{"itemType":"TimelineUser"}`)),
			fakex.TweetReadEntryJSON("tweet-5", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
			fakex.TweetReadModuleJSON("profile-conversation-empty", ""),
			fakex.TweetReadCursorJSON("cursor-top-1", "TOP"),
			fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")))
	})

	page, err := GetUserTweets(ctx, c, "U", TweetTypeTweets, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "100,1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	pinned, plain, thread := page.Items[0], page.Items[1], page.Items[2]
	if pinned.Replies != nil || plain.Replies != nil || plain.Thread != nil || plain.ConversationIDs != nil {
		t.Errorf("stand-alone tweets must carry no conversation: %+v %+v", pinned, plain)
	}
	if got := tweetReadIDs(thread.Replies.Items); got != "3" {
		t.Errorf("Replies = %s", got)
	}
	if got := tweetReadIDs(thread.Thread); got != "2,3" {
		t.Errorf("Thread = %s", got)
	}
	if got := strings.Join(thread.ConversationIDs, ","); got != "2,3" {
		t.Errorf("ConversationIDs = %s", got)
	}
	v := fakex.TweetReadVars(t, fx.Last("/UserTweets?"))
	if v["userId"] != "U" || v["count"] != float64(40) || v["withV2Timeline"] != true {
		t.Errorf("variables = %v", v)
	}
	if _, ok := v["cursor"]; ok {
		t.Errorf("cursor sent on the first page: %v", v)
	}

	// The pinned tweet is only injected on the first page.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "6" || page.NextCursor != "BOTTOM2" {
		t.Fatalf("page 2 = %s, %v", tweetReadIDs(page.Items), err)
	}
}

func TestGetUserTweetsRepliesTab(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/UserTweetsAndReplies?", timelineUserJSON(timelineAddEntriesJSON(
		// [replied-to, the user's reply, the user's follow-up]
		fakex.TweetReadModuleJSON("profile-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["10","11","12"]}}`,
			fakex.TweetReadModuleItemJSON("profile-conversation-a-tweet-10", fakex.TweetReadItemContentJSON("10", "X", "Tweet")),
			fakex.TweetReadModuleItemJSON("profile-conversation-a-tweet-11", timelineVisibilityItemContentJSON("11", "U")),
			fakex.TweetReadModuleItemJSON("profile-conversation-a-tweet-12", fakex.TweetReadItemContentJSON("12", "U", "Tweet"))),
		// Nothing by the user: fall back to the first item.
		fakex.TweetReadModuleJSON("profile-conversation-b", "",
			fakex.TweetReadModuleItemJSON("profile-conversation-b-tweet-20", fakex.TweetReadItemContentJSON("20", "X", "Tweet")),
			fakex.TweetReadModuleItemJSON("profile-conversation-b-tweet-21", fakex.TweetReadItemContentJSON("21", "Y", "Tweet"))),
		fakex.TweetReadEntryJSON("tweet-30", fakex.TweetReadItemContentJSON("30", "U", "Tweet")),
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))

	page, err := GetUserTweets(context.Background(), c, "U", TweetTypeReplies, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "11,12,20,30" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	for _, own := range page.Items[:2] {
		if got := tweetReadIDs(own.Replies.Items); got != "10" {
			t.Errorf("tweet %s: context = %s", own.ID, got)
		}
		// The context was written by somebody else: not a self-thread.
		if own.Thread != nil || strings.Join(own.ConversationIDs, ",") != "10,11,12" {
			t.Errorf("tweet %s: thread %v ids %v", own.ID, own.Thread, own.ConversationIDs)
		}
	}
	if page.Items[2].Replies != nil || page.Items[3].Replies != nil {
		t.Errorf("no context expected: %+v", page.Items[2].Replies)
	}
}

func TestGetUserTweetsMediaTab(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("/UserMedia?", func(call fakex.Call) (int, string) {
		if fakex.TweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// TimelineAddToModule is not the first instruction.
			return 200, timelineUserJSON(`{"type":"TimelineClearCache"}`,
				`{"type":"TimelineAddToModule","moduleEntryId":"profile-grid-0","moduleItems":[`+
					fakex.TweetReadModuleItemJSON("profile-grid-0-tweet-3", fakex.TweetReadItemContentJSON("3", "U", "MediaGrid"))+`]}`,
				timelineAddEntriesJSON(fakex.TweetReadCursorJSON("cursor-top-1", "TOP2"), fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		return 200, timelineUserJSON(timelineAddEntriesJSON(
			fakex.TweetReadModuleJSON("profile-grid-0", "",
				fakex.TweetReadModuleItemJSON("profile-grid-0-tweet-1", fakex.TweetReadItemContentJSON("1", "U", "MediaGrid")),
				fakex.TweetReadModuleItemJSON("profile-grid-0-tweet-2", fakex.TweetReadItemContentJSON("2", "U", "MediaGrid"))),
			fakex.TweetReadCursorJSON("cursor-top-1", "TOP"),
			fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")))
	})
	page, err := GetUserTweets(ctx, c, "U", TweetTypeMedia, 40, "")
	if err != nil || tweetReadIDs(page.Items) != "1,2" || page.NextCursor != "BOTTOM" {
		t.Fatalf("page 1 = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %s, %v", tweetReadIDs(page.Items), err)
	}
}

func TestGetUserTweetsEdges(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	// The type is matched case-insensitively.
	fx.On("/Likes?", timelineUserJSON(timelineAddEntriesJSON(fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "X", "Tweet")))))
	page, err := GetUserTweets(ctx, c, "U", "likes", 0, "CUR")
	if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "" {
		t.Fatalf("likes = %v, %v", page, err)
	}
	// Without a count twifork's default of 40 is sent.
	if v := fakex.TweetReadVars(t, fx.Last("/Likes?")); v["count"] != float64(40) || v["cursor"] != "CUR" || v["userId"] != "U" {
		t.Errorf("variables = %v", v)
	}

	if _, err = GetUserTweets(ctx, c, "U", "Bzdura", 20, ""); err == nil || !strings.Contains(err.Error(), "Tweets, Replies, Media, Likes") {
		t.Fatalf("want an argument error naming the choices, got %v", err)
	}

	fx.On("/UserTweets?", `{"data":{"user":{"result":{"__typename":"UserUnavailable","message":"These posts are protected"}}}}`)
	if _, err = GetUserTweets(ctx, c, "U", TweetTypeTweets, 20, ""); !errors.Is(err, twitg0.ErrUserUnavailable) || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("want ErrUserUnavailable, got %v", err)
	}

	// No timeline at all, and a timeline without entries or cursors.
	for _, body := range []string{`{"data":{"user":{"result":{"__typename":"User"}}}}`, timelineUserJSON(`{"type":"TimelineClearCache"}`)} {
		fx.On("/UserTweets?", body)
		if page, err = GetUserTweets(ctx, c, "U", TweetTypeTweets, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
			t.Fatalf("%s: %v, %v", body, page, err)
		}
	}
}

func TestGetUserHighlightsTweets(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("UserHighlightsTweets", timelineUserJSON(`{"type":"TimelineClearCache"}`, timelineAddEntriesJSON(
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "U", "Tweet")),
		fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "U", "Tweet")),
		fakex.TweetReadCursorJSON("cursor-top-1", "TOP"),
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))
	page, err := GetUserHighlights(ctx, c, "U", 1, "CUR")
	if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page = %v, %v", page, err)
	}
	v := fakex.TweetReadVars(t, fx.Last("UserHighlightsTweets"))
	if v["userId"] != "U" || v["count"] != float64(1) || v["cursor"] != "CUR" || v["withVoice"] != true {
		t.Errorf("variables = %v", v)
	}
	// X ignored count: the surplus comes out of the buffer.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "2" || fx.Count("UserHighlightsTweets") != 1 {
		t.Fatalf("buffered page = %v, %v", page, err)
	}

	fx.On("UserHighlightsTweets", timelineUserJSON(`{"type":"TimelineClearCache"}`))
	if page, err = GetUserHighlights(ctx, c, "U", 20, ""); err != nil || page.Len() != 0 {
		t.Fatalf("empty = %v, %v", page, err)
	}

	// An entry without a readable tweet keeps its place as a nil item, like
	// the None twifork leaves there; the last cursor of a kind wins; and
	// without a count twifork's default of 20 is sent.
	fx.On("UserHighlightsTweets", timelineUserJSON(timelineAddEntriesJSON(
		fakex.TweetReadCursorJSON("cursor-bottom-0", "STALE"),
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "U", "Tweet")),
		fakex.TweetReadEntryJSON("tweet-2", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
		fakex.TweetReadEntryJSON("tweet-3", `{"itemType":"TimelineTweet","tweet_results":{}}`),
		fakex.TweetReadEntryJSON("promoted-tweet-9", fakex.TweetReadItemContentJSON("9", "AD", "Tweet")),
		fakex.TweetReadEntryJSON("tweet-4", fakex.TweetReadItemContentJSON("4", "U", "Tweet")),
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))
	page, err = GetUserHighlights(ctx, c, "U", 0, "")
	if err != nil || tweetReadIDs(page.Items) != "1,nil,nil,4" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q, %v", tweetReadIDs(page.Items), page.NextCursor, err)
	}
	if v := fakex.TweetReadVars(t, fx.Last("UserHighlightsTweets")); v["count"] != float64(20) {
		t.Errorf("variables = %v", v)
	}
}

func timelineHomeJSON(entries ...string) string {
	return `{"data":{"home":{"home_timeline_urt":{"instructions":[` + timelineAddEntriesJSON(entries...) + `]}}}}`
}

// timelineHomeEntries is a home page: two tweets, a conversation module and
// a promoted tweet, closed by the given bottom cursor.
func timelineHomeEntries(cursor string) []string {
	return []string{
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet")),
		fakex.TweetReadModuleJSON("home-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["2","3"]}}`,
			fakex.TweetReadModuleItemJSON("home-conversation-a-tweet-2", fakex.TweetReadItemContentJSON("2", "B", "Tweet")),
			`{"entryId":"home-conversation-a-gap","item":{}}`,
			fakex.TweetReadModuleItemJSON("home-conversation-a-tweet-3", fakex.TweetReadItemContentJSON("3", "C", "Tweet"))),
		fakex.TweetReadEntryJSON("promoted-tweet-4", `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":`+
			`{"__typename":"User","rest_id":"AD","legacy":{}}}},"tweet_results":{"result":`+fakex.TweetReadResultJSON("4", "AD")+`}}`),
		fakex.TweetReadEntryJSON("tweet-5", fakex.TweetReadItemContentJSON("5", "A", "Tweet")),
		fakex.TweetReadCursorJSON("cursor-top-1", "TOP"),
		fakex.TweetReadCursorJSON("cursor-bottom-1", cursor),
	}
}

func TestGetTimeline(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("POST https://x.com/i/api/graphql/-X_hcgQzmHGl29-UXxz4sw/HomeTimeline", func(call fakex.Call) (int, string) {
		if jsonx.Str(timelineBody(t, call), "variables", "cursor") == "BOTTOM" {
			return 200, timelineHomeJSON(fakex.TweetReadEntryJSON("tweet-6", fakex.TweetReadItemContentJSON("6", "A", "Tweet")),
				fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM2"))
		}
		return 200, timelineHomeJSON(timelineHomeEntries("BOTTOM")...)
	})

	page, err := GetHome(ctx, c, nil, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// For You keeps stand-alone tweets only; the module is left out.
	if got := tweetReadIDs(page.Items); got != "1,4" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	body := timelineBody(t, fx.Last("/HomeTimeline"))
	v := jsonx.Map(body, "variables")
	if body["queryId"] != "-X_hcgQzmHGl29-UXxz4sw" || len(jsonx.Map(body, "features")) == 0 ||
		v["count"] != float64(2) || v["requestContext"] != "launch" || v["latestControlAvailable"] != true {
		t.Errorf("body = %v", body)
	}
	if seen, ok := v["seenTweetIds"].([]any); !ok || len(seen) != 0 {
		t.Errorf("seenTweetIds must be an empty list, got %#v", v["seenTweetIds"])
	}
	if _, ok := v["cursor"]; ok {
		t.Errorf("cursor sent on the first page: %v", v)
	}

	// The surplus tweet first, then the next request with the cursor.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "5" || fx.Count("/HomeTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "6" || page.NextCursor != "BOTTOM2" {
		t.Fatalf("page 2 = %s, %v", tweetReadIDs(page.Items), err)
	}
}

func TestGetLatestTimeline(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("POST https://x.com/i/api/graphql/U0cdisy7QFIoTfu3-Okw0A/HomeLatestTimeline", timelineHomeJSON(timelineHomeEntries("BOTTOM")...))

	page, err := GetLatest(ctx, c, []string{"8", "9"}, 0, "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "1,2,3,4,5" || page.NextCursor != "BOTTOM" {
		t.Fatalf("page = %s next %q", got, page.NextCursor)
	}
	for i, want := range []string{"", "2,3", "2,3", "", ""} {
		if got := strings.Join(page.Items[i].ConversationIDs, ","); got != want {
			t.Errorf("tweet %s: ConversationIDs = %q, want %q", page.Items[i].ID, got, want)
		}
	}
	v := jsonx.Map(timelineBody(t, fx.Last("/HomeLatestTimeline")), "variables")
	// Without a count twifork's default of 20 is sent.
	if seen := jsonx.Strs(v, "seenTweetIds"); strings.Join(seen, ",") != "8,9" || v["cursor"] != "CUR" || jsonx.Int(v, "count") != 20 {
		t.Errorf("variables = %v", v)
	}

	// Following pages keep the seen ids and carry the cursor.
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	v = jsonx.Map(timelineBody(t, fx.Last("/HomeLatestTimeline")), "variables")
	if seen := jsonx.Strs(v, "seenTweetIds"); strings.Join(seen, ",") != "8,9" || v["cursor"] != "BOTTOM" {
		t.Errorf("next variables = %v", v)
	}

	fx.On("/HomeLatestTimeline", `{"data":{"home":{}}}`)
	if page, err = GetLatest(ctx, c, nil, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty = %v, %v", page, err)
	}
}
