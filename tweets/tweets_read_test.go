package tweets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/users"
)

// --- canned payload builders shared by the tweet read / timeline tests ---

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

func tweetReadUserIDs(usersList []*users.User) string {
	ids := make([]string, len(usersList))
	for i, u := range usersList {
		ids[i] = u.ID
	}
	return strings.Join(ids, ",")
}

// --- GetByID ---

// tweetReadConversation is a TweetDetail page for focal tweet 2 by user A:
// an ancestor by A and one by B above it, a self-thread continuation with a
// "show more" cursor, a reply thread by others, a related-tweets module and
// a trailing cursor entry given by the caller.
func tweetReadConversation(trailingCursor string) string {
	return tweetReadDetailJSON(
		fakex.TweetReadEntryJSON("tweet-0", fakex.TweetReadItemContentJSON("0", "B", "Tweet")),
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet")),
		fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "A", "Tweet")),
		fakex.TweetReadModuleJSON("conversationthread-3", "",
			fakex.TweetReadModuleItemJSON("conversationthread-3-tweet-3", fakex.TweetReadItemContentJSON("3", "A", "SelfThread")),
			fakex.TweetReadModuleItemJSON("conversationthread-3-tweet-4", fakex.TweetReadItemContentJSON("4", "A", "SelfThread")),
			fakex.TweetReadModuleItemJSON("conversationthread-3-cursor-showmore-9", fmt.Sprintf(tweetReadCursorItemContent, "SHOWMORE")),
		),
		fakex.TweetReadModuleJSON("conversationthread-5", "",
			fakex.TweetReadModuleItemJSON("conversationthread-5-tweet-5", fakex.TweetReadItemContentJSON("5", "B", "Tweet")),
			fakex.TweetReadModuleItemJSON("conversationthread-5-tweetcomposer-x", `{"itemType":"TimelineTweetComposer"}`),
			fakex.TweetReadModuleItemJSON("conversationthread-5-tweet-6", fakex.TweetReadItemContentJSON("6", "C", "Tweet")),
			// A tombstoned reply: no complete tweet, must be skipped.
			fakex.TweetReadModuleItemJSON("conversationthread-5-tweet-66", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
		),
		fakex.TweetReadModuleJSON("tweetdetailrelatedtweets-7", "",
			fakex.TweetReadModuleItemJSON("tweetdetailrelatedtweets-7-tweet-7", fakex.TweetReadItemContentJSON("7", "D", "Tweet")),
		),
		trailingCursor,
	)
}

func TestGetTweetByIDLegacyCursorShape(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	legacyCursor := `{"entryId":"cursor-bottom-1","content":{"entryType":"TimelineTimelineItem","itemContent":` +
		fmt.Sprintf(tweetReadCursorItemContent, "BOTTOM") + `}}`
	fx.OnFunc("TweetDetail", func(call fakex.Call) (int, string) {
		switch cursor, _ := fakex.TweetReadVars(t, call)["cursor"].(string); cursor {
		case "":
			return 200, tweetReadConversation(legacyCursor)
		case "BOTTOM":
			// A further page of replies, trailing cursor in the flat shape.
			return 200, tweetReadDetailJSON(
				fakex.TweetReadModuleJSON("conversationthread-8", "",
					fakex.TweetReadModuleItemJSON("conversationthread-8-tweet-8", fakex.TweetReadItemContentJSON("8", "E", "Tweet"))),
				`{"entryId":"label-1","content":{"entryType":"TimelineTimelineItem","itemContent":{"itemType":"TimelineLabel"}}}`,
				fakex.TweetReadCursorJSON("cursor-bottom-2", "BOTTOM2"),
			)
		case "SHOWMORE":
			return 200, `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"type":"TimelineAddToModule","moduleItems":[` +
				fakex.TweetReadModuleItemJSON("conversationthread-3-tweet-10", fakex.TweetReadItemContentJSON("10", "A", "SelfThread")) + `,` +
				fakex.TweetReadModuleItemJSON("conversationthread-3-cursor-showmore-11", fmt.Sprintf(tweetReadCursorItemContent, "X")) +
				`]}]}}}`
		default:
			t.Errorf("unexpected cursor %q", cursor)
			return 200, tweetReadDetailJSON()
		}
	})

	tweet, err := GetByID(ctx, c, "2", "")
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

	call := fx.Last("TweetDetail")
	v := fakex.TweetReadVars(t, call)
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
	c, fx := fakex.NewClient(t)
	fx.On("TweetDetail", tweetReadConversation(fakex.TweetReadCursorJSON("cursor-bottom-1", "FLAT")))
	tweet, err := GetByID(context.Background(), c, "2", "")
	if err != nil {
		t.Fatal(err)
	}
	if tweet.Replies.NextCursor != "FLAT" || tweet.Replies.Len() != 2 {
		t.Fatalf("Replies = %s next %q", tweetReadIDs(tweet.Replies.Items), tweet.Replies.NextCursor)
	}

	// No trailing cursor entry at all: no next page, and no request for one.
	fx.On("TweetDetail", tweetReadDetailJSON(fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "A", "Tweet"))))
	tweet, err = GetByID(context.Background(), c, "2", "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if fakex.TweetReadVars(t, fx.Last("TweetDetail"))["cursor"] != "CUR" {
		t.Error("cursor not sent")
	}
	if tweet.Replies == nil || tweet.Replies.Len() != 0 || tweet.Replies.NextCursor != "" || tweet.Thread != nil {
		t.Fatalf("bad lone tweet: %+v", tweet.Replies)
	}
	before := fx.Count("TweetDetail")
	if next, err := tweet.Replies.Next(context.Background()); err != nil || next.Len() != 0 || fx.Count("TweetDetail") != before {
		t.Fatalf("Next on the last page must be empty and offline: %v %v", next, err)
	}
}

func TestGetTweetByIDUnavailable(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	// A hidden or nonexistent id: a timeline without the tweet, no errors.
	fx.On("TweetDetail", tweetReadDetailJSON(fakex.TweetReadCursorJSON("cursor-bottom-1", "B")))
	if _, err := GetByID(ctx, c, "2", ""); !errors.Is(err, twitg0.ErrTweetUnavailable) {
		t.Fatalf("want ErrTweetUnavailable, got %v", err)
	}

	fx.On("TweetDetail", `{"errors":[{"message":"_Missing: No status found with that ID."}],"data":{}}`)
	_, err := GetByID(ctx, c, "2", "")
	if !errors.Is(err, twitg0.ErrTweetUnavailable) || !strings.Contains(err.Error(), "No status found") {
		t.Fatalf("want ErrTweetUnavailable with X's message, got %v", err)
	}

	// Errors next to a usable timeline are not fatal.
	fx.On("TweetDetail", strings.Replace(tweetReadConversation(fakex.TweetReadCursorJSON("cursor-bottom-1", "B")),
		`{"data":`, `{"errors":[{"message":"a nested field failed"}],"data":`, 1))
	if tweet, err := GetByID(ctx, c, "2", ""); err != nil || tweet.ID != "2" {
		t.Fatalf("partial errors must not fail the call: %v", err)
	}
}

func TestTweetReadFromNode(t *testing.T) {
	// promotedMetadata sorts before tweet_results; the advertiser's result
	// must not shadow the tweet.
	promoted := `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":` +
		`{"__typename":"User","rest_id":"AD","core":{"screen_name":"ad"},"legacy":{}}}},` +
		`"tweet_results":{"result":` + fakex.TweetReadResultJSON("1", "AD") + `}}`
	visibility := `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetWithVisibilityResults","tweet":` +
		fakex.TweetReadResultJSON("2", "A") + `}}}`
	for name, tc := range map[string]struct{ json, want string }{
		"promoted entry":   {fakex.TweetReadEntryJSON("promoted-tweet-1", promoted), "1"},
		"visibility item":  {fakex.TweetReadModuleItemJSON("x-tweet-2", visibility), "2"},
		"bare itemContent": {promoted, "1"},
		"module":           {fakex.TweetReadModuleJSON("m", "", fakex.TweetReadModuleItemJSON("m-1", `{"itemType":"TimelineTombstone"}`), fakex.TweetReadModuleItemJSON("m-2", visibility)), "2"},
		"bare wrapper":     {`{"result":` + fakex.TweetReadResultJSON("3", "A") + `}`, "3"},
		"tombstone":        {fakex.TweetReadEntryJSON("tweet-4", `{"tweet_results":{"result":{"__typename":"TweetTombstone"}}}`), ""},
		"empty results":    {fakex.TweetReadEntryJSON("tweet-5", `{"tweet_results":{}}`), ""},
		"cursor":           {fakex.TweetReadCursorJSON("cursor-bottom-1", "B"), ""},
		"not an object":    {`"x"`, ""},
	} {
		node, err := jsonx.Decode([]byte(tc.json))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := ""
		if tw := FromData(nil, node); tw != nil {
			got = tw.ID
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestGetThread(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("TweetDetail", tweetReadConversation(fakex.TweetReadCursorJSON("cursor-bottom-1", "B")))
	thread, err := GetThread(context.Background(), c, "2")
	if err != nil {
		t.Fatal(err)
	}
	// Ancestor 0 is by somebody else and is dropped.
	if got := tweetReadIDs(thread); got != "1,2,3,4" {
		t.Fatalf("thread = %s", got)
	}

	fx.On("TweetDetail", tweetReadDetailJSON(fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "A", "Tweet"))))
	if thread, err = GetThread(context.Background(), c, "2"); err != nil || tweetReadIDs(thread) != "2" {
		t.Fatalf("lone tweet thread = %s, %v", tweetReadIDs(thread), err)
	}
}

func TestGetTweetByURL(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("TweetDetail", tweetReadDetailJSON(fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "A", "Tweet"))))
	for _, u := range []string{
		"https://x.com/user/status/2",
		"https://twitter.com/user/statuses/2?s=20",
		"https://fxtwitter.com/user/status/2/photo/1",
	} {
		tweet, err := GetByURL(ctx, c, u)
		if err != nil || tweet.ID != "2" {
			t.Fatalf("%s: %v", u, err)
		}
		if fakex.TweetReadVars(t, fx.Last("TweetDetail"))["focalTweetId"] != "2" {
			t.Errorf("%s: wrong id requested", u)
		}
	}
	before := fx.Count("TweetDetail")
	if _, err := GetByURL(ctx, c, "https://x.com/user"); err == nil || fx.Count("TweetDetail") != before {
		t.Fatalf("want an argument error and no request, got %v", err)
	}
}

func TestTweetUpdate(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("TweetDetail", tweetReadDetailJSON(fakex.TweetReadEntryJSON("tweet-2", fakex.TweetReadItemContentJSON("2", "A", "Tweet"))))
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
	c, fx := fakex.NewClient(t)
	fx.On("TweetResultsByRestIds", `{"data":{"tweetResult":[{"result":`+fakex.TweetReadResultJSON("1", "A")+`},{},`+
		`{"result":{"__typename":"TweetTombstone"}},{"result":`+fakex.TweetReadResultJSON("4", "B")+`}]}}`)
	// Unavailable tweets keep their place as nil entries, like the None
	// twifork leaves there, so results line up with X's answer.
	tweets, err := GetByIDs(context.Background(), c, []string{"1", "2", "3", "4"})
	if err != nil || tweetReadIDs(tweets) != "1,nil,nil,4" {
		t.Fatalf("tweets = %s, %v", tweetReadIDs(tweets), err)
	}
	v := fakex.TweetReadVars(t, fx.Last("TweetResultsByRestIds"))
	if ids, _ := v["tweetIds"].([]any); len(ids) != 4 || ids[3] != "4" || v["withBirdwatchNotes"] != true {
		t.Errorf("variables = %v", v)
	}

	fx.On("TweetResultsByRestIds", `{"data":{}}`)
	if tweets, err = GetByIDs(context.Background(), c, nil); err != nil || len(tweets) != 0 {
		t.Fatalf("empty: %v %v", tweets, err)
	}
	if got := fx.Last("TweetResultsByRestIds").Query["variables"]; !strings.Contains(got, `"tweetIds":[]`) {
		t.Errorf("nil ids must be sent as a list: %s", got)
	}
}

func TestGetSimilarTweets(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("SimilarPosts", `{"data":{"similar_posts":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		fakex.TweetReadEntryJSON("promoted-tweet-2", fakex.TweetReadItemContentJSON("2", "B", "Tweet"))+`,`+
		fakex.TweetReadEntryJSON("tweet-3", fakex.TweetReadItemContentJSON("3", "C", "Tweet"))+`]}]}}}}`)
	tweets, err := (&Tweet{ID: "9", client: c}).GetSimilarTweets(context.Background())
	if err != nil || tweetReadIDs(tweets) != "1,3" {
		t.Fatalf("tweets = %s, %v", tweetReadIDs(tweets), err)
	}
	if v := fakex.TweetReadVars(t, fx.Last("SimilarPosts")); v["tweet_id"] != "9" {
		t.Errorf("variables = %v", v)
	}

	fx.On("SimilarPosts", `{"data":{}}`)
	if tweets, err = GetSimilar(context.Background(), c, "9"); err != nil || len(tweets) != 0 {
		t.Fatalf("empty: %v %v", tweets, err)
	}
}

func tweetReadUserEntryJSON(id string) string {
	return fmt.Sprintf(`{"entryId":"user-%s","content":{"entryType":"TimelineTimelineItem","itemContent":`+
		`{"itemType":"TimelineUser","user_results":{"result":{"__typename":"User","rest_id":%q}}}}}`, id, id)
}

func TestTweetEngagements(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	page := func(cursorSuffix string, ids ...string) string {
		entries := make([]string, 0, len(ids)+3)
		for _, id := range ids {
			entries = append(entries, tweetReadUserEntryJSON(id))
		}
		entries = append(entries,
			// An entry X could not resolve arrives without a result.
			`{"entryId":"user-gone","content":{"itemContent":{"user_results":{}}}}`,
			fakex.TweetReadCursorJSON("cursor-top-1", "TOP"+cursorSuffix),
			fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM"+cursorSuffix))
		return `{"data":{"retweeters_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[` +
			strings.Join(entries, ",") + `]}]}}}}`
	}
	fx.OnFunc("/Retweeters", func(call fakex.Call) (int, string) {
		if fakex.TweetReadVars(t, call)["cursor"] == "BOTTOM1" {
			return 200, page("2", "4")
		}
		return 200, page("1", "1", "2", "3")
	})

	usersList, err := GetRetweeters(ctx, c, "9", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadUserIDs(usersList.Items); got != "1,2" || usersList.NextCursor != "BOTTOM1" || usersList.PreviousCursor != "TOP1" {
		t.Fatalf("page 1 = %s next %q prev %q", got, usersList.NextCursor, usersList.PreviousCursor)
	}
	v := fakex.TweetReadVars(t, fx.Last("/Retweeters"))
	if v["tweetId"] != "9" || v["count"] != float64(2) || v["includePromotedContent"] != true {
		t.Errorf("variables = %v", v)
	}
	// The surplus user is served from the buffer, then the network.
	if usersList, err = usersList.Next(ctx); err != nil || tweetReadUserIDs(usersList.Items) != "3" || fx.Count("/Retweeters") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadUserIDs(usersList.Items), err)
	}
	if usersList, err = usersList.Next(ctx); err != nil || tweetReadUserIDs(usersList.Items) != "4" || usersList.NextCursor != "BOTTOM2" {
		t.Fatalf("page 2 = %s, %v", tweetReadUserIDs(usersList.Items), err)
	}

	// Without a count twifork's default of 40 is sent.
	fx.On("/Favoriters", `{"data":{"favoriters_timeline":{"timeline":{"instructions":[]}}}}`)
	usersList, err = (&Tweet{ID: "9", client: c}).GetFavoriters(ctx, 0, "CUR")
	if err != nil || usersList.Len() != 0 || usersList.NextCursor != "" {
		t.Fatalf("empty favoriters: %+v %v", usersList, err)
	}
	if v := fakex.TweetReadVars(t, fx.Last("/Favoriters")); v["cursor"] != "CUR" || v["tweetId"] != "9" || v["count"] != float64(40) {
		t.Errorf("variables = %v", v)
	}

	// A promoted account carries the advertiser next to the user, under a
	// key that sorts first; the entry's own user must still be the one
	// returned.
	fx.On("/Favoriters", `{"data":{"favoriters_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		`{"entryId":"user-1","content":{"itemContent":{"itemType":"TimelineUser","promotedMetadata":{"advertiser_results":{"result":`+
		`{"__typename":"User","rest_id":"AD"}}},"user_results":{"result":{"__typename":"User","rest_id":"1"}}}}}]}]}}}}`)
	if usersList, err = GetFavoriters(ctx, c, "9", 0, ""); err != nil || tweetReadUserIDs(usersList.Items) != "1" {
		t.Fatalf("promoted entry = %s, %v", tweetReadUserIDs(usersList.Items), err)
	}
}

func TestTweetReadTrailingCursor(t *testing.T) {
	entry := func(id, content string) []any {
		v, err := jsonx.Decode([]byte(`[{"entryId":"tweet-1"},{"entryId":"` + id + `","content":` + content + `}]`))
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
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("BirdwatchFetchOneNote", `{"data":{"birdwatch_note_by_rest_id":{"rest_id":"77","created_at":1700000000000,
	 "can_appeal":true,"appeal_status":"NotAppealed","is_media_note":false,"helpful_tags":["Clear","GoodSources"],
	 "birdwatch_profile":{"alias":"Calm Owl"},"tweet_results":{"result":{"rest_id":"9"}},
	 "data_v1":{"summary":{"text":"Context."},"misleading_tags":["MissingImportantContext"],"trustworthy_sources":true}}}}`)
	note, err := GetCommunityNote(ctx, c, "77")
	if err != nil {
		t.Fatal(err)
	}
	if note.ID != "77" || note.Text != "Context." || note.TweetID != "9" || !note.TrustworthySources || !note.CanAppeal ||
		note.IsMediaNote || note.AppealStatus != "NotAppealed" || note.CreatedAt != 1700000000000 ||
		strings.Join(note.MisleadingTags, ",") != "MissingImportantContext" || strings.Join(note.HelpfulTags, ",") != "Clear,GoodSources" ||
		jsonx.Str(note.BirdwatchProfile, "alias") != "Calm Owl" {
		t.Fatalf("bad note: %+v", note)
	}
	if v := fakex.TweetReadVars(t, fx.Last("BirdwatchFetchOneNote")); v["note_id"] != "77" {
		t.Errorf("variables = %v", v)
	}

	stale := &CommunityNote{ID: "77", client: c}
	if err := stale.Update(ctx); err != nil || stale.Text != "Context." {
		t.Fatalf("update: %v %+v", err, stale)
	}

	fx.On("BirdwatchFetchOneNote", `{"data":{}}`)
	if _, err = GetCommunityNote(ctx, c, "77"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	fx.On("BirdwatchFetchOneNote", `{"data":{"birdwatch_note_by_rest_id":{"rest_id":"77"}}}`)
	if _, err = GetCommunityNote(ctx, c, "77"); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
}
