package twitg0

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func searchTimelineJSON(instructions ...string) string {
	return `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[` +
		strings.Join(instructions, ",") + `]}}}}}`
}

func searchReplaceCursorJSON(entryID, value string) string {
	return fmt.Sprintf(`{"type":"TimelineReplaceEntry","entry_id_to_replace":%q,"entry":%s}`, entryID, tweetReadCursorJSON(entryID, value))
}

func TestSearchTweet(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.onFunc("SearchTimeline", func(call fakeCall) (int, string) {
		if tweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// Later pages carry their cursors in trailing replace-entry
			// instructions instead of among the entries.
			return 200, searchTimelineJSON(
				timelineAddEntriesJSON(tweetReadEntryJSON("tweet-4", tweetReadItemContentJSON("4", "A", "Tweet"))),
				searchReplaceCursorJSON("cursor-top-0", "TOP2"),
				searchReplaceCursorJSON("cursor-bottom-0", "BOTTOM2"))
		}
		return 200, searchTimelineJSON(timelineAddEntriesJSON(
			tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "A", "Tweet")),
			// The advertiser of a promoted tweet must not shadow the tweet.
			tweetReadEntryJSON("promoted-tweet-9", tweetReadItemContentJSON("9", "AD", "Tweet")),
			tweetReadEntryJSON("tweet-2", `{"itemType":"TimelineTweet","promotedMetadata":{"advertiser_results":{"result":`+
				`{"__typename":"User","rest_id":"AD","legacy":{}}}},"tweet_results":{"result":`+tweetReadResultJSON("2", "B")+`}}`),
			tweetReadEntryJSON("tweet-5", `{"itemType":"TimelineTweet","tweet_results":{"result":{"__typename":"TweetTombstone"}}}`),
			tweetReadModuleJSON("who-to-follow-1", ""),
			tweetReadEntryJSON("tweet-3", tweetReadItemContentJSON("3", "C", "Tweet")),
			tweetReadCursorJSON("cursor-top-0", "TOP"),
			tweetReadCursorJSON("cursor-bottom-0", "BOTTOM")))
	})

	// The product is matched case-insensitively, like the Python original.
	page, err := c.SearchTweet(ctx, "golang", "latest", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadIDs(page.Items); got != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page 1 = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	call := fx.last("SearchTimeline")
	v := tweetReadVars(t, call)
	if call.Method != "GET" || v["rawQuery"] != "golang" || v["product"] != "Latest" || v["count"] != float64(2) ||
		v["querySource"] != "typed_query" || v["withGrokTranslatedBio"] != true {
		t.Errorf("%s variables = %v", call.Method, v)
	}
	if _, ok := v["cursor"]; ok || call.Query["features"] != mustJSON(searchTimelineFeatures) {
		t.Errorf("cursor sent on the first page, or wrong features: %v", call.Query)
	}

	// The surplus tweet first, then the next request with the cursor.
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || fx.count("SearchTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadIDs(page.Items), err)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "4" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %s next %q prev %q, %v", tweetReadIDs(page.Items), page.NextCursor, page.PreviousCursor, err)
	}
	if v = tweetReadVars(t, fx.last("SearchTimeline")); v["cursor"] != "BOTTOM" || v["product"] != "Latest" || v["count"] != float64(2) {
		t.Errorf("page 2 variables = %v", v)
	}

	// Without a count twifork's default of 20 is sent.
	if _, err = c.SearchTweet(ctx, "golang", SearchTop, 0, ""); err != nil {
		t.Fatal(err)
	}
	if v = tweetReadVars(t, fx.last("SearchTimeline")); v["count"] != float64(20) || v["product"] != "Top" {
		t.Errorf("default variables = %v", v)
	}

	// No timeline, no instructions, and a last instruction without an
	// entry (TerminateTimeline): all empty pages without cursors.
	for _, body := range []string{`{"data":{}}`, searchTimelineJSON(),
		searchTimelineJSON(timelineAddEntriesJSON(), `{"type":"TimelineTerminateTimeline","direction":"Top"}`)} {
		fx.on("SearchTimeline", body)
		if page, err = c.SearchTweet(ctx, "golang", SearchLatest, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "" || page.PreviousCursor != "" {
			t.Fatalf("%s: %v, %v", body, page, err)
		}
	}
}

func TestSearchTweetMedia(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.onFunc("SearchTimeline", func(call fakeCall) (int, string) {
		if tweetReadVars(t, call)["cursor"] == "BOTTOM" {
			// Later pages append to the grid module.
			return 200, searchTimelineJSON(
				`{"type":"TimelineAddToModule","moduleEntryId":"search-grid-0","moduleItems":[`+
					tweetReadModuleItemJSON("search-grid-0-tweet-3", tweetReadItemContentJSON("3", "C", "Tweet"))+`]}`,
				timelineAddEntriesJSON(tweetReadCursorJSON("cursor-top-1", "TOP2"), tweetReadCursorJSON("cursor-bottom-1", "BOTTOM2")))
		}
		// The first page is one grid module followed by the cursors.
		return 200, searchTimelineJSON(timelineAddEntriesJSON(
			tweetReadModuleJSON("search-grid-0", "",
				tweetReadModuleItemJSON("search-grid-0-tweet-1", tweetReadItemContentJSON("1", "A", "Tweet")),
				tweetReadModuleItemJSON("search-grid-0-tweet-2", tweetReadItemContentJSON("2", "B", "Tweet"))),
			tweetReadCursorJSON("cursor-top-0", "TOP"),
			tweetReadCursorJSON("cursor-bottom-0", "BOTTOM")))
	})

	page, err := c.SearchTweet(ctx, "gopher", "MEDIA", 20, "")
	if err != nil || tweetReadIDs(page.Items) != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("page 1 = %v, %v", page, err)
	}
	if v := tweetReadVars(t, fx.last("SearchTimeline")); v["product"] != "Media" {
		t.Errorf("variables = %v", v)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadIDs(page.Items) != "3" || page.NextCursor != "BOTTOM2" || page.PreviousCursor != "TOP2" {
		t.Fatalf("page 2 = %v, %v", page, err)
	}

	// A first page whose first entry is not a module holds no media.
	fx.on("SearchTimeline", searchTimelineJSON(timelineAddEntriesJSON(
		tweetReadCursorJSON("cursor-top-0", "TOP"), tweetReadCursorJSON("cursor-bottom-0", "BOTTOM"))))
	if page, err = c.SearchTweet(ctx, "gopher", SearchMedia, 20, ""); err != nil || page.Len() != 0 || page.NextCursor != "BOTTOM" || page.PreviousCursor != "TOP" {
		t.Fatalf("empty media page = %v, %v", page, err)
	}
}

func TestSearchUser(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("SearchTimeline", searchTimelineJSON(timelineAddEntriesJSON(
		tweetReadUserEntryJSON("1"),
		// A promoted account carries the advertiser next to the user, under
		// a key that sorts first; the entry's own user must be the one
		// returned.
		`{"entryId":"user-2","content":{"itemContent":{"itemType":"TimelineUser","promotedMetadata":{"advertiser_results":{"result":`+
			`{"__typename":"User","rest_id":"AD"}}},"user_results":{"result":{"__typename":"User","rest_id":"2"}}}}}`,
		// An entry X could not resolve arrives without a result.
		`{"entryId":"user-gone","content":{"itemContent":{"itemType":"TimelineUser","user_results":{}}}}`,
		tweetReadModuleJSON("module-1", ""),
		tweetReadUserEntryJSON("3"),
		tweetReadCursorJSON("cursor-top-0", "TOP"),
		tweetReadCursorJSON("cursor-bottom-0", "BOTTOM"))))

	page, err := c.SearchUser(ctx, "gopher", 2, "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if got := tweetReadUserIDs(page.Items); got != "1,2" || page.NextCursor != "BOTTOM" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next %q prev %q", got, page.NextCursor, page.PreviousCursor)
	}
	v := tweetReadVars(t, fx.last("SearchTimeline"))
	if v["rawQuery"] != "gopher" || v["product"] != "People" || v["count"] != float64(2) || v["cursor"] != "CUR" {
		t.Errorf("variables = %v", v)
	}
	if page, err = page.Next(ctx); err != nil || tweetReadUserIDs(page.Items) != "3" || fx.count("SearchTimeline") != 1 {
		t.Fatalf("buffered page = %s, %v", tweetReadUserIDs(page.Items), err)
	}

	// Without a count twifork's default of 20 is sent.
	fx.on("SearchTimeline", `{"data":{}}`)
	if page, err = c.SearchUser(ctx, "gopher", 0, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("empty = %v, %v", page, err)
	}
	v = tweetReadVars(t, fx.last("SearchTimeline"))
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
		entry, err := decodeJSON([]byte(tc.entry))
		if err != nil {
			t.Fatal(err)
		}
		if got := getStr(searchUserResult(entry), "rest_id"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
