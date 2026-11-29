package search

import (
	"context"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
)

func TestBuildQuery(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		opts Options
		want string
	}{
		{"zero value", "golang", Options{}, "golang"},
		{"everything", "go", Options{
			ExactPhrases:    []string{"hello world", "gopher"},
			OrKeywords:      []string{"cat", "dog"},
			ExcludeKeywords: []string{"spam", "ads"},
			Hashtags:        []string{"a", "b"},
			FromUser:        "alice",
			ToUser:          "bob",
			Place:           "New York",
			MentionedUsers:  []string{"carol", "dave"},
			Filters:         []Filter{FilterMedia, FilterLinks},
			ExcludeFilters:  []Filter{FilterRetweets, "replies"},
			URLs:            []string{"example.com", "go.dev"},
			Since:           "2024-01-01",
			Until:           "2024-02-01",
			Positive:        true,
			Negative:        true,
			Question:        true,
		}, `go "hello world" "gopher" cat OR dog -"spam" -"ads" #a #b from:alice to:bob place:"New York"` +
			` @carol @dave filter:media filter:links -filter:retweets -filter:replies url:example.com url:go.dev` +
			` since:2024-01-01 until:2024-02-01 :) :( ?`},
		{"single values", "", Options{OrKeywords: []string{"cat"}, Negative: true}, " cat :("},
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
	c, fx := fakex.NewClient(t)
	fx.On("SearchTimeline", `{"data":{}}`)
	page, err := TweetsByDate(context.Background(), c, "python", "2024-01-01", "2024-02-01", Top, 10, "CUR")
	if err != nil || page.Len() != 0 {
		t.Fatal(page, err)
	}
	v := fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if v["rawQuery"] != "python since:2024-01-01 until:2024-02-01" || v["product"] != "Top" || v["count"] != float64(10) || v["cursor"] != "CUR" {
		t.Errorf("variables = %v", v)
	}

	// twifork's defaults: the Latest tab, 20 tweets, no cursor.
	if _, err = TweetsByDate(context.Background(), c, "python", "2024-01-01", "2024-02-01", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	v = fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
	if _, hasCursor := v["cursor"]; v["product"] != "Latest" || v["count"] != float64(20) || hasCursor {
		t.Errorf("default variables = %v", v)
	}
}

func TestGetUserMentions(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("SearchTimeline", `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[`+
		fakex.TweetReadEntryJSON("tweet-1", fakex.TweetReadItemContentJSON("1", "A", "Tweet"))+`,`+
		fakex.TweetReadCursorJSON("cursor-bottom-1", "BOTTOM")+`]}]}}}}}`)
	for _, name := range []string{"gopher", "@gopher", "@@gopher"} {
		page, err := GetUserMentions(ctx, c, name, 0, "")
		if err != nil || tweetReadIDs(page.Items) != "1" || page.NextCursor != "BOTTOM" {
			t.Fatalf("%s: %v, %v", name, page, err)
		}
		v := fakex.TweetReadVars(t, fx.Last("SearchTimeline"))
		if v["rawQuery"] != "@gopher" || v["product"] != "Latest" || v["count"] != float64(20) {
			t.Errorf("%s: variables = %v", name, v)
		}
	}
	// A handle that merely contains digits is fine; a bare user id is not.
	if _, err := GetUserMentions(ctx, c, "user123", 20, ""); err != nil {
		t.Fatal(err)
	}
	before := fx.Count("SearchTimeline")
	for _, id := range []string{"1234567890", "@1234567890"} {
		if _, err := GetUserMentions(ctx, c, id, 20, ""); err == nil || fx.Count("SearchTimeline") != before {
			t.Fatalf("%s: want an argument error and no request, got %v", id, err)
		}
	}
}
