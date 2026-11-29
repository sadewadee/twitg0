package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// --- canned payload builders shared by the tweet read / timeline tests ---

// tweetReadResultJSON is a minimal GraphQL tweet result by user userID.
func tweetReadResultJSON(id, userID string) string {
	return fmt.Sprintf(`{"__typename":"Tweet","rest_id":%q,"core":{"user_results":{"result":`+
		`{"__typename":"User","rest_id":%q,"core":{"screen_name":%q}}}},"legacy":{"full_text":%q}}`,
		id, userID, "user"+userID, "text "+id)
}

// tweetReadItemContentJSON is the itemContent of a tweet; display may be "".
func tweetReadItemContentJSON(id, userID, display string) string {
	return fmt.Sprintf(`{"itemType":"TimelineTweet","tweet_results":{"result":%s},"tweetDisplayType":%q}`,
		tweetReadResultJSON(id, userID), display)
}

// tweetReadEntryJSON is a stand-alone timeline entry.
func tweetReadEntryJSON(entryID, itemContent string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineItem","itemContent":%s}}`, entryID, itemContent)
}

// tweetReadModuleItemJSON is one item of a module.
func tweetReadModuleItemJSON(entryID, itemContent string) string {
	return fmt.Sprintf(`{"entryId":%q,"item":{"itemContent":%s}}`, entryID, itemContent)
}

// tweetReadModuleJSON is a module entry; extra is spliced into its content
// (e.g. `,"metadata":{...}`).
func tweetReadModuleJSON(entryID, extra string, items ...string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineModule","items":[%s]%s}}`,
		entryID, strings.Join(items, ","), extra)
}

// tweetReadCursorJSON is a cursor entry in the flat (current) shape.
func tweetReadCursorJSON(entryID, value string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineCursor","value":%q}}`, entryID, value)
}

const tweetReadCursorItemContent = `{"itemType":"TimelineTimelineCursor","value":%q}`

func tweetReadDetailJSON(entries ...string) string {
	return `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineClearCache"},` +
		`{"type":"TimelineAddEntries","entries":[` + strings.Join(entries, ",") + `]}]}}}`
}

// tweetReadIDs joins the tweet ids; a nil entry reads "nil".
func tweetReadIDs(tweets []*Tweet) string {
	ids := make([]string, len(tweets))
	for i, t := range tweets {
		ids[i] = "nil"
		if t != nil {
			ids[i] = t.ID
		}
	}
	return strings.Join(ids, ",")
}

func tweetReadUserIDs(users []*User) string {
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	return strings.Join(ids, ",")
}

// tweetReadVars decodes the GraphQL variables of a GET call.
func tweetReadVars(t *testing.T, call fakeCall) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(call.Query["variables"]), &v); err != nil {
		t.Fatalf("variables %q: %v", call.Query["variables"], err)
	}
	return v
}

// --- GetTweetByID ---

// tweetReadConversation is a TweetDetail page for focal tweet 2 by user A:
// an ancestor by A and one by B above it, a self-thread continuation with a
// "show more" cursor, a reply thread by others, a related-tweets module and
// a trailing cursor entry given by the caller.
func tweetReadConversation(trailingCursor string) string {
	return tweetReadDetailJSON(
		tweetReadEntryJSON("tweet-0", tweetReadItemContentJSON("0", "B", "Tweet")),
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "A", "Tweet")),
		tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "A", "Tweet")),
		tweetReadModuleJSON("conversationthread-3", "",
			tweetReadModuleItemJSON("conversationthread-3-tweet-3", tweetReadItemContentJSON("3", "A", "SelfThread")),
			tweetReadModuleItemJSON("conversationthread-3-tweet-4", tweetReadItemContentJSON("4", "A", "SelfThread")),
			tweetReadModuleItemJSON("conversationthread-3-cursor-showmore-9", fmt.Sprintf(tweetReadCursorItemContent, "SHOWMORE")),
		),
		tweetReadModuleJSON("conversationthread-5", "",
			tweetReadModuleItemJSON("conversationthread-5-tweet-5", tweetReadItemContentJSON("5", "B", "Tweet")),
			tweetReadModuleItemJSON("conversationthread-5-tweetcomposer-x", `{"itemType":"TimelineTweetComposer"}`),
			tweetReadModuleItemJSON("conversationthread-5-tweet-6", tweetReadItemContentJSON("6", "C", "Tweet")),
			// A tombstoned reply: no complete tweet, must be skipped.
			tweetReadModuleItemJSON("conversationthread-5-tweet-66", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
		),
		tweetReadModuleJSON("tweetdetailrelatedtweets-7", "",
			tweetReadModuleItemJSON("tweetdetailrelatedtweets-7-tweet-7", tweetReadItemContentJSON("7", "D", "Tweet")),
		),
		trailingCursor,
	)
}

func TestGetTweetByIDLegacyCursorShape(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	legacyCursor := `{"entryId":"cursor-bottom-1","content":{"entryType":"TimelineTimelineItem","itemContent":` +
		fmt.Sprintf(tweetReadCursorItemContent, "BOTTOM") + `}}`
	fx.onFunc("TweetDetail", func(call fakeCall) (int, string) {
		switch cursor, _ := tweetReadVars(t, call)["cursor"].(string); cursor {
		case "":
			return 200, tweetReadConversation(legacyCursor)
		case "BOTTOM":
			// A further page of replies, trailing cursor in the flat shape.
			return 200, tweetReadDetailJSON(
				tweetReadModuleJSON("conversationthread-8", "",
					tweetReadModuleItemJSON("conversationthread-8-tweet-8", tweetReadItemContentJSON("8", "E", "Tweet"))),
				`{"entryId":"label-1","content":{"entryType":"TimelineTimelineItem","itemContent":{"itemType":"TimelineLabel"}}}`,
				tweetReadCursorJSON("cursor-bottom-2", "BOTTOM2"),
			)
		case "SHOWMORE":
			return 200, `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineAddToModule","moduleItems":[` +
				tweetReadModuleItemJSON("conversationthread-3-tweet-10", tweetReadItemContentJSON("10", "A", "SelfThread")) + `,` +
				tweetReadModuleItemJSON("conversationthread-3-cursor-showmore-11", fmt.Sprintf(tweetReadCursorItemContent, "X")) +
				`]}]}}}`
		default:
			t.Errorf("unexpected cursor %q", cursor)
			return 200, tweetReadDetailJSON()
		}
	})

	tweet, err := c.GetTweetByID(ctx, "2", "")
	if err != nil {
		t.Fatal(err)
	}
	if tweet.ID != "2" || tweet.Text != "text 2" || tweet.User.ID != "A" {
		t.Fatalf("bad tweet: %+v", tweet)
	}
	if got := tweetReadIDs(tweet.ReplyTo); got != "0,1" {
		t.Errorf("ReplyTo = %s", got)
	}
	if got := tweetReadIDs(tweet.RelatedTweets); got != "7" {
		t.Errorf("RelatedTweets = %s", got)
	}
	if got := tweetReadIDs(tweet.Thread); got != "2,3,4" {
		t.Errorf("Thread = %s", got)
	}
	if got := tweetReadIDs(tweet.Replies.Items); got != "3,5" || tweet.Replies.NextCursor != "BOTTOM" {
		t.Fatalf("Replies = %s next %q", got, tweet.Replies.NextCursor)
	}
	thread, other := tweet.Replies.Items[0], tweet.Replies.Items[1]
	if got := tweetReadIDs(thread.Replies.Items); got != "4" || thread.Replies.NextCursor != "SHOWMORE" {
		t.Errorf("thread replies = %s next %q", got, thread.Replies.NextCursor)
	}
	if got := tweetReadIDs(other.Replies.Items); got != "6" || other.Replies.NextCursor != "" {
		t.Errorf("other replies = %s next %q", got, other.Replies.NextCursor)
	}

	call := fx.last("TweetDetail")
	v := tweetReadVars(t, call)
	if v["focalTweetId"] != "2" || v["withV2Timeline"] != true || v["with_rux_injections"] != false {
		t.Errorf("variables = %v", v)
	}
	if _, ok := v["cursor"]; ok {
		t.Errorf("cursor sent on the first page: %v", v)
	}
	if call.Query["fieldToggles"] != `{"withAuxiliaryUserLabels":false}` || call.Query["features"] == "" {
		t.Errorf("query = %v", call.Query)
	}

	// "Show more replies" inside the thread: one shot, no further page.
	more, err := thread.Replies.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(more.Items); got != "10" || more.NextCursor != "" {
		t.Errorf("show more = %s next %q", got, more.NextCursor)
	}

	// More top-level replies, then the page after that through its cursor.
	page, err := tweet.Replies.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "8" || page.NextCursor != "BOTTOM2" {
		t.Errorf("more replies = %s next %q", got, page.NextCursor)
	}
	if other, err := other.Replies.Next(ctx); err != nil || other.Len() != 0 {
		t.Errorf("a reply thread without cursor must end: %v %v", other, err)
	}
}

func TestGetTweetByIDFlatCursorShape(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("TweetDetail", tweetReadConversation(tweetReadCursorJSON("cursor-bottom-1", "FLAT")))
	tweet, err := c.GetTweetByID(context.Background(), "2", "")
	if err != nil {
		t.Fatal(err)
	}
	if tweet.Replies.NextCursor != "FLAT" || tweet.Replies.Len() != 2 {
		t.Fatalf("Replies = %s next %q", tweetReadIDs(tweet.Replies.Items), tweet.Replies.NextCursor)
	}

	// No trailing cursor entry at all: no next page, and no request for one.
	fx.on("TweetDetail", tweetReadDetailJSON(tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "A", "Tweet"))))
	tweet, err = c.GetTweetByID(context.Background(), "2", "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if tweetReadVars(t, fx.last("TweetDetail"))["cursor"] != "CUR" {
		t.Error("cursor not sent")
	}
	if tweet.Replies == nil || tweet.Replies.Len() != 0 || tweet.Replies.NextCursor != "" || tweet.Thread != nil {
		t.Fatalf("bad lone tweet: %+v", tweet.Replies)
	}
	before := fx.count("TweetDetail")
	if next, err := tweet.Replies.Next(context.Background()); err != nil || next.Len() != 0 || fx.count("TweetDetail") != before {
		t.Fatalf("Next on the last page must be empty and offline: %v %v", next, err)
	}
}

func TestGetTweetByIDUnavailable(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()

	// A hidden or nonexistent id: a timeline without the tweet, no errors.
	fx.on("TweetDetail", tweetReadDetailJSON(tweetReadCursorJSON("cursor-bottom-1", "B")))
	if _, err := c.GetTweetByID(ctx, "2", ""); !errors.Is(err, ErrTweetUnavailable) {
		t.Fatalf("want ErrTweetUnavailable, got %v", err)
	}

	fx.on("TweetDetail", `{"errors":[{"message":"_Missing: No status found with that ID."}],"data":{}}`)
	_, err := c.GetTweetByID(ctx, "2", "")
	if !errors.Is(err, ErrTweetUnavailable) || !strings.Contains(err.Error(), "No status found") {
		t.Fatalf("want ErrTweetUnavailable with X's message, got %v", err)
	}

	// Errors next to a usable timeline are not fatal.
	fx.on("TweetDetail", strings.Replace(tweetReadConversation(tweetReadCursorJSON("cursor-bottom-1", "B")),
		`{"data":`, `{"errors":[{"message":"a nested field failed"}],"data":`, 1))
	if tweet, err := c.GetTweetByID(ctx, "2", ""); err != nil || tweet.ID != "2" {
		t.Fatalf("partial errors must not fail the call: %v", err)
	}
}

func TestTweetReadFromNode(t *testing.T) {
	// promotedMetadata sorts before tweet_results; the advertiser's result
	// must not shadow the tweet.
	promoted := `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":` +
		`{"__typename":"User","rest_id":"AD","core":{"screen_name":"ad"},"legacy":{}}}},` +
		`"tweet_results":{"result":` + tweetReadResultJSON("1", "AD") + `}}`
	visibility := `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetWithVisibilityResults","tweet":` +
		tweetReadResultJSON("2", "A") + `}}}`
	for name, tc := range map[string]struct{ json, want string }{
		"promoted entry":   {tweetReadEntryJSON("promoted-tweet-1", promoted), "1"},
		"visibility item":  {tweetReadModuleItemJSON("x-tweet-2", visibility), "2"},
		"bare itemContent": {promoted, "1"},
		"module":           {tweetReadModuleJSON("m", "", tweetReadModuleItemJSON("m-1", `{"itemType":"TimelineTombstone"}`), tweetReadModuleItemJSON("m-2", visibility)), "2"},
		"bare wrapper":     {`{"result":` + tweetReadResultJSON("3", "A") + `}`, "3"},
		"tombstone":        {tweetReadEntryJSON("tweet-4", `{"tweet_results":{"result":{"__typename":"TweetTombstone"}}}`), ""},
		"empty results":    {tweetReadEntryJSON("tweet-5", `{"tweet_results":{}}`), ""},
		"cursor":           {tweetReadCursorJSON("cursor-bottom-1", "B"), ""},
		"not an object":    {`"x"`, ""},
	} {
		node, err := decodeJSON([]byte(tc.json))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := ""
		if tw := tweetFromData(nil, node); tw != nil {
			got = tw.ID
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestGetThread(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("TweetDetail", tweetReadConversation(tweetReadCursorJSON("cursor-bottom-1", "B")))
	thread, err := c.GetThread(context.Background(), "2")
	if err != nil {
		t.Fatal(err)
	}
	// Ancestor 0 is by somebody else and is dropped.
	if got := tweetReadIDs(thread); got != "1,2,3,4" {
		t.Fatalf("thread = %s", got)
	}

	fx.on("TweetDetail", tweetReadDetailJSON(tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "A", "Tweet"))))
	if thread, err = c.GetThread(context.Background(), "2"); err != nil || tweetReadIDs(thread) != "2" {
		t.Fatalf("lone tweet thread = %s, %v", tweetReadIDs(thread), err)
	}
}

func TestGetTweetByURL(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("TweetDetail", tweetReadDetailJSON(tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "A", "Tweet"))))
	for _, u := range []string{
		"https://x.com/user/status/2",
		"https://twitter.com/user/statuses/2?s=20",
		"https://fxtwitter.com/user/status/2/photo/1",
	} {
		tweet, err := c.GetTweetByURL(ctx, u)
		if err != nil || tweet.ID != "2" {
			t.Fatalf("%s: %v", u, err)
		}
		if tweetReadVars(t, fx.last("TweetDetail"))["focalTweetId"] != "2" {
			t.Errorf("%s: wrong id requested", u)
		}
	}
	before := fx.count("TweetDetail")
	if _, err := c.GetTweetByURL(ctx, "https://x.com/user"); err == nil || fx.count("TweetDetail") != before {
		t.Fatalf("want an argument error and no request, got %v", err)
	}
}

func TestTweetUpdate(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("TweetDetail", tweetReadDetailJSON(tweetReadEntryJSON("tweet-2", tweetReadItemContentJSON("2", "A", "Tweet"))))
	tweet := &Tweet{ID: "2", client: c}
	if err := tweet.Update(context.Background()); err != nil || tweet.Text != "text 2" || tweet.Replies == nil {
		t.Fatalf("update: %v %+v", err, tweet)
	}
	if err := (&Tweet{ID: "2"}).Update(context.Background()); err == nil {
		t.Fatal("a detached tweet must not update")
	}
}

// --- the smaller reads ---

func TestGetTweetsByIDs(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("TweetResultsByRestIds", `{"data":{"tweetResult":[{"result":`+tweetReadResultJSON("1", "A")+`},{},`+
		`{"result":{"__typename":"TweetTombstone"}},{"result":`+tweetReadResultJSON("4", "B")+`}]}}`)
	// Unavailable tweets keep their place as nil entries, like the None
	// twifork leaves there, so results line up with X's answer.
	tweets, err := c.GetTweetsByIDs(context.Background(), []string{"1", "2", "3", "4"})
	if err != nil || tweetReadIDs(tweets) != "1,nil,nil,4" {
		t.Fatalf("tweets = %s, %v", tweetReadIDs(tweets), err)
	}
	v := tweetReadVars(t, fx.last("TweetResultsByRestIds"))
	if ids, _ := v["tweetIds"].([]any); len(ids) != 4 || ids[3] != "4" || v["withBirdwatchNotes"] != true {
		t.Errorf("variables = %v", v)
	}

	fx.on("TweetResultsByRestIds", `{"data":{}}`)
	if tweets, err = c.GetTweetsByIDs(context.Background(), nil); err != nil || len(tweets) != 0 {
		t.Fatalf("empty: %v %v", tweets, err)
	}
	if got := fx.last("TweetResultsByRestIds").Query["variables"]; !strings.Contains(got, `"tweetIds":[]`) {
		t.Errorf("nil ids must be sent as a list: %s", got)
	}
}

func TestGetSimilarTweets(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("SimilarPosts", `{"data":{"similar_posts":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		tweetReadEntryJSON("promoted-tweet-2", tweetReadItemContentJSON("2", "B", "Tweet"))+`,`+
		tweetReadEntryJSON("tweet-3", tweetReadItemContentJSON("3", "C", "Tweet"))+`]}]}}}}`)
	tweets, err := (&Tweet{ID: "9", client: c}).GetSimilarTweets(context.Background())
	if err != nil || tweetReadIDs(tweets) != "1,3" {
		t.Fatalf("tweets = %s, %v", tweetReadIDs(tweets), err)
	}
	if v := tweetReadVars(t, fx.last("SimilarPosts")); v["tweet_id"] != "9" {
		t.Errorf("variables = %v", v)
	}

	fx.on("SimilarPosts", `{"data":{}}`)
	if tweets, err = c.GetSimilarTweets(context.Background(), "9"); err != nil || len(tweets) != 0 {
		t.Fatalf("empty: %v %v", tweets, err)
	}
}

func tweetReadUserEntryJSON(id string) string {
	return fmt.Sprintf(`{"entryId":"user-%s","content":{"entryType":"TimelineTimelineItem","itemContent":`+
		`{"itemType":"TimelineUser","user_results":{"result":{"__typename":"User","rest_id":%q}}}}}`, id, id)
}

func TestTweetEngagements(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	page := func(cursorSuffix string, ids ...string) string {
		entries := make([]string, 0, len(ids)+3)
		for _, id := range ids {
			entries = append(entries, tweetReadUserEntryJSON(id))
		}
		entries = append(entries,
			// An entry X could not resolve arrives without a result.
			`{"entryId":"user-gone","content":{"itemContent":{"user_results":{}}}}`,
			tweetReadCursorJSON("cursor-top-1", "TOP"+cursorSuffix),
			tweetReadCursorJSON("cursor-bottom-1", "BOTTOM"+cursorSuffix))
		return `{"data":{"retweeters_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[` +
			strings.Join(entries, ",") + `]}]}}}}`
	}
	fx.onFunc("/Retweeters", func(call fakeCall) (int, string) {
		if tweetReadVars(t, call)["cursor"] == "BOTTOM1" {
			return 200, page("2", "4")
		}
		return 200, page("1", "1", "2", "3")
	})

	users, err := c.GetRetweeters(ctx, "9", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadUserIDs(users.Items); got != "1,2" || users.NextCursor != "BOTTOM1" || users.PreviousCursor != "TOP1" {
		t.Fatalf("page 1 = %s next %q prev %q", got, users.NextCursor, users.PreviousCursor)
	}
	v := tweetReadVars(t, fx.last("/Retweeters"))
	if v["tweetId"] != "9" || v["count"] != float64(2) || v["includePromotedContent"] != true {
		t.Errorf("variables = %v", v)
	}
	// The surplus user is served from the buffer, then the network.
	if users, err = users.Next(ctx); err != nil || tweetReadUserIDs(users.Items) != "3" || fx.count("/Retweeters") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadUserIDs(users.Items), err)
	}
	if users, err = users.Next(ctx); err != nil || tweetReadUserIDs(users.Items) != "4" || users.NextCursor != "BOTTOM2" {
		t.Fatalf("page 2 = %s, %v", tweetReadUserIDs(users.Items), err)
	}

	// Without a count twifork's default of 40 is sent.
	fx.on("/Favoriters", `{"data":{"favoriters_timeline":{"timeline":{"instructions":[]}}}}`)
	users, err = (&Tweet{ID: "9", client: c}).GetFavoriters(ctx, 0, "CUR")
	if err != nil || users.Len() != 0 || users.NextCursor != "" {
		t.Fatalf("empty favoriters: %+v %v", users, err)
	}
	if v := tweetReadVars(t, fx.last("/Favoriters")); v["cursor"] != "CUR" || v["tweetId"] != "9" || v["count"] != float64(40) {
		t.Errorf("variables = %v", v)
	}

	// A promoted account carries the advertiser next to the user, under a
	// key that sorts first; the entry's own user must still be the one
	// returned.
	fx.on("/Favoriters", `{"data":{"favoriters_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		`{"entryId":"user-1","content":{"itemContent":{"itemType":"TimelineUser","promotedMetadata":{"advertiser_results":{"result":`+
		`{"__typename":"User","rest_id":"AD"}}},"user_results":{"result":{"__typename":"User","rest_id":"1"}}}}}]}]}}}}`)
	if users, err = c.GetFavoriters(ctx, "9", 0, ""); err != nil || tweetReadUserIDs(users.Items) != "1" {
		t.Fatalf("promoted entry = %s, %v", tweetReadUserIDs(users.Items), err)
	}
}

func TestTweetReadTrailingCursor(t *testing.T) {
	entry := func(id, content string) []any {
		v, err := decodeJSON([]byte(`[{"entryId":"tweet-1"},{"entryId":"` + id + `","content":` + content + `}]`))
		if err != nil {
			t.Fatal(err)
		}
		return v.([]any)
	}
	for _, tc := range []struct{ name, id, content, want string }{
		{"legacy", "cursor-bottom-1", `{"itemContent":{"value":"LEGACY"}}`, "LEGACY"},
		{"flat", "cursor-bottom-1", `{"value":"FLAT"}`, "FLAT"},
		{"both: the legacy place wins", "cursor-bottom-1", `{"value":"FLAT","itemContent":{"value":"LEGACY"}}`, "LEGACY"},
		{"not a cursor", "tweet-2", `{"value":"FLAT"}`, ""},
		{"no value", "cursor-bottom-1", `{}`, ""},
	} {
		if got := tweetReadTrailingCursor(entry(tc.id, tc.content)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := tweetReadTrailingCursor(nil); got != "" {
		t.Errorf("no entries: got %q", got)
	}
}

func TestGetCommunityNote(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("BirdwatchFetchOneNote", `{"data":{"birdwatch_note_by_rest_id":{"rest_id":"77","created_at":1700000000000,
	 "can_appeal":true,"appeal_status":"NotAppealed","is_media_note":false,"helpful_tags":["Clear","GoodSources"],
	 "birdwatch_profile":{"alias":"Calm Owl"},"tweet_results":{"result":{"rest_id":"9"}},
	 "data_v1":{"summary":{"text":"Context."},"misleading_tags":["MissingImportantContext"],"trustworthy_sources":true}}}}`)
	note, err := c.GetCommunityNote(ctx, "77")
	if err != nil {
		t.Fatal(err)
	}
	if note.ID != "77" || note.Text != "Context." || note.TweetID != "9" || !note.TrustworthySources || !note.CanAppeal ||
		note.IsMediaNote || note.AppealStatus != "NotAppealed" || note.CreatedAt != 1700000000000 ||
		strings.Join(note.MisleadingTags, ",") != "MissingImportantContext" || strings.Join(note.HelpfulTags, ",") != "Clear,GoodSources" ||
		getStr(note.BirdwatchProfile, "alias") != "Calm Owl" {
		t.Fatalf("bad note: %+v", note)
	}
	if v := tweetReadVars(t, fx.last("BirdwatchFetchOneNote")); v["note_id"] != "77" {
		t.Errorf("variables = %v", v)
	}

	stale := &CommunityNote{ID: "77", client: c}
	if err := stale.Update(ctx); err != nil || stale.Text != "Context." {
		t.Fatalf("update: %v %+v", err, stale)
	}

	fx.on("BirdwatchFetchOneNote", `{"data":{}}`)
	if _, err = c.GetCommunityNote(ctx, "77"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	fx.on("BirdwatchFetchOneNote", `{"data":{"birdwatch_note_by_rest_id":{"rest_id":"77"}}}`)
	if _, err = c.GetCommunityNote(ctx, "77"); !errors.Is(err, ErrTwitter) {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
}
