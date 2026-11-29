package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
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
		tweetReadResultJSON(id, userID) + `}}}`
}

// timelineBody decodes the JSON body of a GraphQL POST.
func timelineBody(t *testing.T, call fakeCall) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(call.Body), &v); err != nil {
		t.Fatalf("body %q: %v", call.Body, err)
	}
	return v
}

func TestGetUserTweetsTab(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	pin := `{"type":"TimelinePinEntry","entry":` + tweetReadEntryJSON("tweet-100", tweetReadItemContentJSON("100", "U", "Tweet")) + `}`
	fx.onFunc("/UserTweets?", func(call fakeCall) (int, string) {
		if tweetReadVars(t, call)["cursor"] == "BOTTOM" {
			return 200, timelineUserJSON(pin, timelineAddEntriesJSON(
				tweetReadEntryJSON("tweet-6", tweetReadItemContentJSON("6", "U", "Tweet")),
				tweetReadCursorJSON("cursor-top-1", "TOP2"),
				tweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		return 200, timelineUserJSON(`{"type":"TimelineClearCache"}`, pin, timelineAddEntriesJSON(
			tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "U", "Tweet")),
			tweetReadModuleJSON("profile-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["2","3"]}}`,
				tweetReadModuleItemJSON("profile-conversation-a-tweet-2", tweetReadItemContentJSON("2", "U", "SelfThread")),
				tweetReadModuleItemJSON("profile-conversation-a-tweet-3", tweetReadItemContentJSON("3", "U", "SelfThread"))),
			// The pinned tweet heading a module arrives a second time.
			tweetReadModuleJSON("profile-conversation-b", "",
				tweetReadModuleItemJSON("profile-conversation-b-tweet-100", tweetReadItemContentJSON("100", "U", "SelfThread")),
				tweetReadModuleItemJSON("profile-conversation-b-tweet-101", tweetReadItemContentJSON("101", "U", "SelfThread"))),
			tweetReadEntryJSON("promoted-tweet-9", tweetReadItemContentJSON("9", "AD", "Tweet")),
			tweetReadModuleJSON("who-to-follow-1", "", tweetReadModuleItemJSON("who-to-follow-1-user-7", `{"itemType":"TimelineUser"}`)),
			tweetReadEntryJSON("tweet-5", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
			tweetReadModuleJSON("profile-conversation-empty", ""),
			tweetReadCursorJSON("cursor-top-1", "TOP"),
			tweetReadCursorJSON("cursor-bottom-1", "BOTTOM")))
	})

	page, err := c.GetUserTweets(ctx, "U", TweetTypeTweets, 40, "")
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
	v := tweetReadVars(t, fx.last("/UserTweets?"))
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
	c, fx := newTestClient(t)
	fx.on("/UserTweetsAndReplies?", timelineUserJSON(timelineAddEntriesJSON(
		// [replied-to, the user's reply, the user's follow-up]
		tweetReadModuleJSON("profile-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["10","11","12"]}}`,
			tweetReadModuleItemJSON("profile-conversation-a-tweet-10", tweetReadItemContentJSON("10", "X", "Tweet")),
			tweetReadModuleItemJSON("profile-conversation-a-tweet-11", timelineVisibilityItemContentJSON("11", "U")),
			tweetReadModuleItemJSON("profile-conversation-a-tweet-12", tweetReadItemContentJSON("12", "U", "Tweet"))),
		// Nothing by the user: fall back to the first item.
		tweetReadModuleJSON("profile-conversation-b", "",
			tweetReadModuleItemJSON("profile-conversation-b-tweet-20", tweetReadItemContentJSON("20", "X", "Tweet")),
			tweetReadModuleItemJSON("profile-conversation-b-tweet-21", tweetReadItemContentJSON("21", "Y", "Tweet"))),
		tweetReadEntryJSON("tweet-30", tweetReadItemContentJSON("30", "U", "Tweet")),
		tweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))

	page, err := c.GetUserTweets(context.Background(), "U", TweetTypeReplies, 40, "")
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
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.onFunc("/UserMedia?", func(call fakeCall) (int, string) {
		if tweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// TimelineAddToModule is not the first instruction.
			return 200, timelineUserJSON(`{"type":"TimelineClearCache"}`,
				`{"type":"TimelineAddToModule","moduleEntryId":"profile-grid-0","moduleItems":[`+
					tweetReadModuleItemJSON("profile-grid-0-tweet-3", tweetReadItemContentJSON("3", "U", "MediaGrid"))+`]}`,
				timelineAddEntriesJSON(tweetReadCursorJSON("cursor-top-1", "TOP2"), tweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		return 200, timelineUserJSON(timelineAddEntriesJSON(
			tweetReadModuleJSON("profile-grid-0", "",
				tweetReadModuleItemJSON("profile-grid-0-tweet-1", tweetReadItemContentJSON("1", "U", "MediaGrid")),
				tweetReadModuleItemJSON("profile-grid-0-tweet-2", tweetReadItemContentJSON("2", "U", "MediaGrid"))),
			tweetReadCursorJSON("cursor-top-1", "TOP"),
			tweetReadCursorJSON("cursor-bottom-1", "BOTTOM")))
	})
	page, err := c.GetUserTweets(ctx, "U", TweetTypeMedia, 40, "")
	if err != nil || tweetReadIDs(page.Items) != "1,2" || page.NextCursor != "BOTTOM" {
		t.Fatalf("page 1 = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %s, %v", tweetReadIDs(page.Items), err)
	}
}

func TestGetUserTweetsEdges(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()

	// The type is matched case-insensitively, like the Python original.
	fx.on("/Likes?", timelineUserJSON(timelineAddEntriesJSON(tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "X", "Tweet")))))
	page, err := (&User{ID: "U", client: c}).GetTweets(ctx, "likes", 0, "CUR")
	if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "" {
		t.Fatalf("likes = %v, %v", page, err)
	}
	// Without a count twifork's default of 40 is sent.
	if v := tweetReadVars(t, fx.last("/Likes?")); v["count"] != float64(40) || v["cursor"] != "CUR" || v["userId"] != "U" {
		t.Errorf("variables = %v", v)
	}

	if _, err = c.GetUserTweets(ctx, "U", "Bzdura", 20, ""); err == nil || !strings.Contains(err.Error(), "Tweets, Replies, Media, Likes") {
		t.Fatalf("want an argument error naming the choices, got %v", err)
	}

	fx.on("/UserTweets?", `{"data":{"user":{"result":{"__typename":"UserUnavailable","message":"These posts are protected"}}}}`)
	if _, err = c.GetUserTweets(ctx, "U", TweetTypeTweets, 20, ""); !errors.Is(err, ErrUserUnavailable) || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("want ErrUserUnavailable, got %v", err)
	}

	// No timeline at all, and a timeline without entries or cursors.
	for _, body := range []string{`{"data":{"user":{"result":{"__typename":"User"}}}}`, timelineUserJSON(`{"type":"TimelineClearCache"}`)} {
		fx.on("/UserTweets?", body)
		if page, err = c.GetUserTweets(ctx, "U", TweetTypeTweets, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
			t.Fatalf("%s: %v, %v", body, page, err)
		}
	}
}

func TestGetUserHighlightsTweets(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("UserHighlightsTweets", timelineUserJSON(`{"type":"TimelineClearCache"}`, timelineAddEntriesJSON(
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "U", "Tweet")),
		tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "U", "Tweet")),
		tweetReadCursorJSON("cursor-top-1", "TOP"),
		tweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))
	page, err := (&User{ID: "U", client: c}).GetHighlightsTweets(ctx, 1, "CUR")
	if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page = %v, %v", page, err)
	}
	v := tweetReadVars(t, fx.last("UserHighlightsTweets"))
	if v["userId"] != "U" || v["count"] != float64(1) || v["cursor"] != "CUR" || v["withVoice"] != true {
		t.Errorf("variables = %v", v)
	}
	// X ignored count: the surplus comes out of the buffer.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "2" || fx.count("UserHighlightsTweets") != 1 {
		t.Fatalf("buffered page = %v, %v", page, err)
	}

	fx.on("UserHighlightsTweets", timelineUserJSON(`{"type":"TimelineClearCache"}`))
	if page, err = c.GetUserHighlightsTweets(ctx, "U", 20, ""); err != nil || page.Len() != 0 {
		t.Fatalf("empty = %v, %v", page, err)
	}

	// An entry without a readable tweet keeps its place as a nil item, like
	// the None twifork leaves there; the last cursor of a kind wins; and
	// without a count twifork's default of 20 is sent.
	fx.on("UserHighlightsTweets", timelineUserJSON(timelineAddEntriesJSON(
		tweetReadCursorJSON("cursor-bottom-0", "STALE"),
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "U", "Tweet")),
		tweetReadEntryJSON("tweet-2", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
		tweetReadEntryJSON("tweet-3", `{"itemType":"TimelineTweet","tweet_results":{}}`),
		tweetReadEntryJSON("promoted-tweet-9", tweetReadItemContentJSON("9", "AD", "Tweet")),
		tweetReadEntryJSON("tweet-4", tweetReadItemContentJSON("4", "U", "Tweet")),
		tweetReadCursorJSON("cursor-bottom-1", "BOTTOM"))))
	page, err = c.GetUserHighlightsTweets(ctx, "U", 0, "")
	if err != nil || tweetReadIDs(page.Items) != "1,nil,nil,4" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q, %v", tweetReadIDs(page.Items), page.NextCursor, err)
	}
	if v := tweetReadVars(t, fx.last("UserHighlightsTweets")); v["count"] != float64(20) {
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
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "A", "Tweet")),
		tweetReadModuleJSON("home-conversation-a", `,"metadata":{"conversationMetadata":{"allTweetIds":["2","3"]}}`,
			tweetReadModuleItemJSON("home-conversation-a-tweet-2", tweetReadItemContentJSON("2", "B", "Tweet")),
			`{"entryId":"home-conversation-a-gap","item":{}}`,
			tweetReadModuleItemJSON("home-conversation-a-tweet-3", tweetReadItemContentJSON("3", "C", "Tweet"))),
		tweetReadEntryJSON("promoted-tweet-4", `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":`+
			`{"__typename":"User","rest_id":"AD","legacy":{}}}},"tweet_results":{"result":`+tweetReadResultJSON("4", "AD")+`}}`),
		tweetReadEntryJSON("tweet-5", tweetReadItemContentJSON("5", "A", "Tweet")),
		tweetReadCursorJSON("cursor-top-1", "TOP"),
		tweetReadCursorJSON("cursor-bottom-1", cursor),
	}
}

func TestGetTimeline(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.onFunc("POST https://x.com/i/api/graphql/-X_hcgQzmHGl29-UXxz4sw/HomeTimeline", func(call fakeCall) (int, string) {
		if getStr(timelineBody(t, call), "variables", "cursor") == "BOTTOM" {
			return 200, timelineHomeJSON(tweetReadEntryJSON("tweet-6", tweetReadItemContentJSON("6", "A", "Tweet")),
				tweetReadCursorJSON("cursor-bottom-1", "BOTTOM2"))
		}
		return 200, timelineHomeJSON(timelineHomeEntries("BOTTOM")...)
	})

	page, err := c.GetTimeline(ctx, nil, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// For You keeps stand-alone tweets only; the module is left out.
	if got := tweetReadIDs(page.Items); got != "1,4" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	body := timelineBody(t, fx.last("/HomeTimeline"))
	v := getMap(body, "variables")
	if body["queryId"] != "-X_hcgQzmHGl29-UXxz4sw" || len(getMap(body, "features")) == 0 ||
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
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "5" || fx.count("/HomeTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "6" || page.NextCursor != "BOTTOM2" {
		t.Fatalf("page 2 = %s, %v", tweetReadIDs(page.Items), err)
	}
}

func TestGetLatestTimeline(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("POST https://x.com/i/api/graphql/U0cdisy7QFIoTfu3-Okw0A/HomeLatestTimeline", timelineHomeJSON(timelineHomeEntries("BOTTOM")...))

	page, err := c.GetLatestTimeline(ctx, []string{"8", "9"}, 0, "CUR")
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
	v := getMap(timelineBody(t, fx.last("/HomeLatestTimeline")), "variables")
	// Without a count twifork's default of 20 is sent.
	if seen := getStrSlice(v, "seenTweetIds"); strings.Join(seen, ",") != "8,9" || v["cursor"] != "CUR" || getInt(v, "count") != 20 {
		t.Errorf("variables = %v", v)
	}

	// Following pages keep the seen ids and carry the cursor.
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	v = getMap(timelineBody(t, fx.last("/HomeLatestTimeline")), "variables")
	if seen := getStrSlice(v, "seenTweetIds"); strings.Join(seen, ",") != "8,9" || v["cursor"] != "BOTTOM" {
		t.Errorf("next variables = %v", v)
	}

	fx.on("/HomeLatestTimeline", `{"data":{"home":{}}}`)
	if page, err = c.GetLatestTimeline(ctx, nil, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty = %v, %v", page, err)
	}
}
