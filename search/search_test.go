package search

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/users"
)

func searchTimelineJSON(instructions ...string) string {
	return `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[` +
		strings.Join(instructions, ",") + `]}}}}}`
}

func searchAddEntriesJSON(entries ...string) string {
	return `{"type":"TimelineAddEntries","entries":[` + strings.Join(entries, ",") + `]}`
}

func searchReplaceCursorJSON(entryID, value string) string {
	return fmt.Sprintf(`{"type":"TimelineReplaceEntry","entry_id_to_replace":%q,"entry":%s}`, entryID, fakex.TweetReadCursorJSON(entryID, value))
}

func searchUserEntryJSON(id string) string {
	return fmt.Sprintf(`{"entryId":"user-%s","content":{"entryType":"TimelineTimelineItem","itemContent":`+
		`{"itemType":"TimelineUser","user_results":{"result":{"__typename":"User","rest_id":%q}}}}}`, id, id)
}

func searchUserIDs(us []*users.User) string {
	ids := make([]string, len(us))
	for i, u := range us {
		ids[i] = u.ID
	}
	return strings.Join(ids, ",")
}

func TestSearchTweet(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("SearchTimeline", func(call fakex.Call) (int, string) {
		if fakex.TweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// Later pages carry their cursors in trailing replace-entry
			// instructions instead of among the entries.
			return 200, searchTimelineJSON(
				searchAddEntriesJSON(fakex.TweetReadEntryJSON("tweet-4", fakex.TweetReadItemContentJSON("4", "A", "Tweet"))),
				searchReplaceCursorJSON("cursor-top-0", "TOP2"),
				searchReplaceCursorJSON("cursor-bottom-0", "BOTTOM2"))
		}
		return 200, searchTimelineJSON(searchAddEntriesJSON(
			fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet")),
			// The advertiser of a promoted tweet must not shadow the tweet.
			fakex.TweetReadEntryJSON("promoted-tweet-9", fakex.TweetReadItemContentJSON("9", "AD", "Tweet")),
			fakex.TweetReadEntryJSON("tweet-2", `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":`+
				`{"__typename":"User","rest_id":"AD","legacy":{}}}},"tweet_results":{"result":`+fakex.TweetReadResultJSON("2", "B")+`}}`),
			fakex.TweetReadEntryJSON("tweet-5", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
			fakex.TweetReadModuleJSON("who-to-follow-1", ""),
			fakex.TweetReadEntryJSON("tweet-3", fakex.TweetReadItemContentJSON("3", "C", "Tweet")),
			fakex.TweetReadCursorJSON("cursor-top-0", "TOP"),
			fakex.TweetReadCursorJSON("cursor-bottom-0", "BOTTOM")))
	})

	// The product is matched case-insensitively, like the Python original.
	page, err := Tweets(ctx, c, "golang", "latest", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page 1 = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	call := fx.Last("SearchTimeline")
	v := fakex.TweetReadVars(t, call)
	if call.Method != "GET" || v["rawQuery"] != "golang" || v["product"] != "Latest" || v["count"] != float64(2) ||
		v["querySource"] != "typed_query" || v["withGrokTranslatedBio"] != true {
		t.Errorf("%s variables = %v", call.Method, v)
	}
	if _, ok := v["cursor"]; ok || call.Query["features"] != core.MustJSON(api.SearchTimelineFeatures) {
		t.Errorf("cursor sent on the first page, or wrong features: %v", call.Query)
	}

	// The surplus tweet first, then the next request with the cursor.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || fx.Count("SearchTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "4" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %s next %q prev %q, %v", tweetReadIDs(page.Items), page.NextCursor, page.PreviousCursor, err)
	}
	if v = fakex.TweetReadVars(t, fx.Last("SearchTimeline")); v["cursor"] != "BOTTOM" || v["product"] != "Latest" || v["count"] != float64(2) {
		t.Errorf("page 2 variables = %v", v)
	}

	// Without a count twifork's default of 20 is sent.
	if _, err = Tweets(ctx, c, "golang", Top, 0, ""); err != nil {
		t.Fatal(err)
	}
	if v = fakex.TweetReadVars(t, fx.Last("SearchTimeline")); v["count"] != float64(20) || v["product"] != "Top" {
		t.Errorf("default variables = %v", v)
	}

	// No timeline, no instructions, and a last instruction without an
	// entry (TerminateTimeline): all empty pages without cursors.
	for _, body := range []string{`{"data":{}}`, searchTimelineJSON(),
		searchTimelineJSON(searchAddEntriesJSON(), `{"type":"TimelineTerminateTimeline","direction":"Top"}`)} {
		fx.On("SearchTimeline", body)
		if page, err = Tweets(ctx, c, "golang", Latest, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" || page.PreviousCursor != "" {
			t.Fatalf("%s: %v, %v", body, page, err)
		}
	}
}

func TestSearchTweetMedia(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.OnFunc("SearchTimeline", func(call fakex.Call) (int, string) {
		if fakex.TweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// Later pages append to the grid module.
			return 200, searchTimelineJSON(
				`{"type":"TimelineAddToModule","moduleEntryId":"search-grid-0","moduleItems":[`+
					fakex.TweetReadModuleItemJSON("search-grid-0-tweet-3", fakex.TweetReadItemContentJSON("3", "C", "Tweet"))+`]}`,
				searchAddEntriesJSON(fakex.TweetReadCursorJSON("cursor-top-1", "TOP2"), fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		// The first page is one grid module followed by the cursors.
		return 200, searchTimelineJSON(searchAddEntriesJSON(
			fakex.TweetReadModuleJSON("search-grid-0", "",
				fakex.TweetReadModuleItemJSON("search-grid-0-tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet")),
				fakex.TweetReadModuleItemJSON("search-grid-0-tweet-2", fakex.TweetReadItemContentJSON("2", "B", "Tweet"))),
			fakex.TweetReadCursorJSON("cursor-top-0", "TOP"),
			fakex.TweetReadCursorJSON("cursor-bottom-0", "BOTTOM")))
	})

	page, err := Tweets(ctx, c, "gopher", "MEDIA", 20, "")
	if err != nil || tweetReadIDs(page.Items) != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page 1 = %v, %v", page, err)
	}
	if v := fakex.TweetReadVars(t, fx.Last("SearchTimeline")); v["product"] != "Media" {
		t.Errorf("variables = %v", v)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %v, %v", page, err)
	}

	// A first page whose first entry is not a module holds no media.
	fx.On("SearchTimeline", searchTimelineJSON(searchAddEntriesJSON(
		fakex.TweetReadCursorJSON("cursor-top-0", "TOP"), fakex.TweetReadCursorJSON("cursor-bottom-0", "BOTTOM"))))
	if page, err = Tweets(ctx, c, "gopher", Media, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("empty media page = %v, %v", page, err)
	}
}

func TestSearchUser(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("SearchTimeline", searchTimelineJSON(searchAddEntriesJSON(
		searchUserEntryJSON("1"),
		// A promoted account carries the advertiser next to the user; the
		// entry's own user must be the one returned.
		`{"entryId":"user-2","content":{"itemContent":{"itemType":"TimelineUser","promotedMetadata":{"advertiser_results":{"result":`+
			`{"__typename":"User","rest_id":"AD"}}},"user_results":{"result":{"__typename":"User","rest_id":"2"}}}}}`,
		// An entry X could not resolve arrives without a result.
		`{"entryId":"user-gone","content":{"itemContent":{"itemType":"TimelineUser","user_results":{}}}}`,
		fakex.TweetReadModuleJSON("module-1", ""),
		searchUserEntryJSON("3"),
		fakex.TweetReadCursorJSON("cursor-top-0", "TOP"),
		fakex.TweetReadCursorJSON("cursor-bottom-0", "BOTTOM"))))

	page, err := Users(ctx, c, "gopher", 2, "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if got := searchUserIDs(page.Items); got != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	v := fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if v["rawQuery"] != "gopher" || v["product"] != "People" || v["count"] != float64(2) || v["cursor"] != "CUR" {
		t.Errorf("variables = %v", v)
	}
	if page, err = page.Next(ctx); err != nil || searchUserIDs(page.Items) != "3" || fx.Count("SearchTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", searchUserIDs(page.Items), err)
	}

	// Without a count twifork's default of 20 is sent.
	fx.On("SearchTimeline", `{"data":{}}`)
	if page, err = Users(ctx, c, "gopher", 0, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty = %v, %v", page, err)
	}
	v = fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if _, hasCursor := v["cursor"]; v["count"] != float64(20) || hasCursor {
		t.Errorf("default variables = %v", v)
	}
}

func TestSearchUserResult(t *testing.T) {
	for _, tc := range []struct{ name, entry, want string }{
		{"plain", `{"content":{"itemContent":{"user_results":{"result":{"rest_id":"1"}}}}}`, "1"},
		{"advertiser first", `{"content":{"itemContent":{"promotedMetadata":{"advertiser_results":{"result":{"rest_id":"AD"}}},` +
			`"user_results":{"result":{"rest_id":"1"}}}}}`, "1"},
		// With no user of its own the generic search still answers what
		// twifork's find_dict would.
		{"another shape", `{"content":{"itemContent":{"wrapped":{"result":{"rest_id":"7"}}}}}`, "7"},
		{"unresolved", `{"content":{"itemContent":{"user_results":{}}}}`, ""},
	} {
		entry, err := jsonx.Decode([]byte(tc.entry))
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonx.Str(userResult(entry), "rest_id"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
