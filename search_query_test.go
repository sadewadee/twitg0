package twitg0

import (
	"context"
	"testing"
)

func TestBuildQuery(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		opts SearchOptions
		want string
	}{
		{"zero value", "golang", SearchOptions{}, "golang"},
		{"everything", "go", SearchOptions{
			ExactPhrases:    []string{"hello world", "gopher"},
			OrKeywords:      []string{"cat", "dog"},
			ExcludeKeywords: []string{"spam", "ads"},
			Hashtags:        []string{"a", "b"},
			FromUser:        "alice",
			ToUser:          "bob",
			Place:           "New York",
			MentionedUsers:  []string{"carol", "dave"},
			Filters:         []SearchFilter{SearchFilterMedia, SearchFilterLinks},
			ExcludeFilters:  []SearchFilter{SearchFilterRetweets, "replies"},
			URLs:            []string{"example.com", "go.dev"},
			Since:           "2024-01-01",
			Until:           "2024-02-01",
			Positive:        true,
			Negative:        true,
			Question:        true,
		}, `go "hello world" "gopher" cat OR dog -"spam" -"ads" #a #b from:alice to:bob place:"New York"` +
			` @carol @dave filter:media filter:links -filter:retweets -filter:replies url:example.com url:go.dev` +
			` since:2024-01-01 until:2024-02-01 :) :( ?`},
		{"single values", "", SearchOptions{OrKeywords: []string{"cat"}, Negative: true}, " cat :("},
	} {
		if got := BuildQuery(tc.text, &tc.opts); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
	if got := BuildQuery("golang", nil); got != "golang" {
		t.Errorf("nil options: got %q", got)
	}
}

func TestSearchTweetsByDate(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("SearchTimeline", `{"data":{}}`)
	page, err := c.SearchTweetsByDate(context.Background(), "python", "2024-01-01", "2024-02-01", SearchTop, 10, "CUR")
	if err != nil || page.Len() != 0 {
		t.Fatal(page, err)
	}
	v := tweetReadVars(t, fx.last("SearchTimeline"))
	if v["rawQuery"] != "python since:2024-01-01 until:2024-02-01" || v["product"] != "Top" || v["count"] != float64(10) || v["cursor"] != "CUR" {
		t.Errorf("variables = %v", v)
	}

	// twifork's defaults: the Latest tab, 20 tweets, no cursor.
	if _, err = c.SearchTweetsByDate(context.Background(), "python", "2024-01-01", "2024-02-01", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	v = tweetReadVars(t, fx.last("SearchTimeline"))
	if _, hasCursor := v["cursor"]; v["product"] != "Latest" || v["count"] != float64(20) || hasCursor {
		t.Errorf("default variables = %v", v)
	}
}

func TestGetUserMentions(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("SearchTimeline", `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		tweetReadEntryJSON("tweet-1", tweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		tweetReadCursorJSON("cursor-bottom-1", "BOTTOM")+`]}]}}}}}`)
	for _, name := range []string{"gopher", "@gopher", "@@gopher"} {
		page, err := c.GetUserMentions(ctx, name, 0, "")
		if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "BOTTOM" {
			t.Fatalf("%s: %v, %v", name, page, err)
		}
		v := tweetReadVars(t, fx.last("SearchTimeline"))
		if v["rawQuery"] != "@gopher" || v["product"] != "Latest" || v["count"] != float64(20) {
			t.Errorf("%s: variables = %v", name, v)
		}
	}
	// A handle that merely contains digits is fine; a bare user id is not.
	if _, err := c.GetUserMentions(ctx, "user123", 20, ""); err != nil {
		t.Fatal(err)
	}
	before := fx.count("SearchTimeline")
	for _, id := range []string{"1234567890", "@1234567890"} {
		if _, err := c.GetUserMentions(ctx, id, 20, ""); err == nil || fx.count("SearchTimeline") != before {
			t.Fatalf("%s: want an argument error and no request, got %v", id, err)
		}
	}
}
