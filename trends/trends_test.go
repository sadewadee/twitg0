package trends

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/fakex"
)

const trendsTimelineJSON = `{"data":{"timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[
 {"entryId":"trend-a","content":{"itemContent":{"itemType":"TimelineTrend","name":"#golang",
   "trend_metadata":{"meta_description":"12.3K posts","domain_context":"Trending in Tech"},
   "grouped_trends":[{"name":"gopher"},{"name":"generics"}]}}},
 {"entryId":"trend-b","content":{"itemContent":{"itemType":"TimelineSomethingElse","name":"skip me"}}},
 {"entryId":"stories-1","content":{"items":[
   {"item":{"itemContent":{"itemType":"TimelineTrend","name":"World Cup"}}},
   {"item":{"itemContent":{"itemType":"TimelineTweet"}}},
   {"item":{}}]}},
 {"entryId":"trend-c","content":{"itemContent":{"itemType":"TimelineTrend","name":"third"}}},
 {"entryId":"cursor-bottom","content":{"value":"x"}}
]}]}}}}`

func TestGetTrends(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("GenericTimelineById", trendsTimelineJSON)

	trends, err := Get(ctx, c, TrendsNews, 0, &TrendsOptions{ExtraVariables: map[string]any{"candidate_source": "trends"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(trends) != 3 || trends[1].Name != "World Cup" || trends[2].Name != "third" {
		t.Fatalf("trends = %v", trends)
	}
	first := trends[0]
	if first.Name != "#golang" || first.TweetsCount != "12.3K posts" || first.DomainContext != "Trending in Tech" ||
		strings.Join(first.GroupedTrends, ",") != "gopher,generics" || first.String() != `<Trend name="#golang">` {
		t.Errorf("bad trend: %+v", first)
	}
	v := fx.Last("GenericTimelineById").Query["variables"]
	if !strings.Contains(v, `"timelineId":"`+api.TimelineIDs["news"]+`"`) || !strings.Contains(v, `"candidate_source":"trends"`) {
		t.Errorf("variables = %s", v)
	}

	// X hands back its own number of trends; count trims.
	if _, err = Get(ctx, c, TrendsNews, 0, nil); err != nil || !strings.Contains(fx.Last("GenericTimelineById").Query["variables"], `"count":20`) {
		t.Errorf("count 0 must send the default 20: %v", err)
	}
	if trends, err = Get(ctx, c, "Trending", 2, nil); err != nil || len(trends) != 2 {
		t.Fatalf("trimmed trends = %v, %v", trends, err)
	}
	if v = fx.Last("GenericTimelineById").Query["variables"]; !strings.Contains(v, `"timelineId":"`+api.TimelineIDs["trending"]+`"`) || !strings.Contains(v, `"count":2`) {
		t.Errorf("variables = %s", v)
	}

	// An unknown category is an empty answer, as in twifork, and costs no
	// request.
	before := len(fx.Calls())
	if trends, err = Get(ctx, c, "politics", 20, nil); err != nil || len(trends) != 0 || len(fx.Calls()) != before {
		t.Errorf("unknown category: %v, %v, %d requests", trends, err, len(fx.Calls())-before)
	}
}

func TestGetTrendsRetries(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("GenericTimelineById", `{"data":{"timeline":{"timeline":{"instructions":[]}}}}`)

	// An empty answer is retried a bounded number of times, then accepted.
	trends, err := Get(ctx, c, TrendsSports, 20, nil)
	if err != nil || len(trends) != 0 || fx.Count("GenericTimelineById") != 3 {
		t.Fatalf("%v, %v after %d requests", trends, err, fx.Count("GenericTimelineById"))
	}
	if _, err = Get(ctx, c, TrendsSports, 20, &TrendsOptions{Attempts: 1}); err != nil || fx.Count("GenericTimelineById") != 4 {
		t.Fatalf("%v after %d requests", err, fx.Count("GenericTimelineById"))
	}
	// A negative number turns retrying off too.
	if _, err = Get(ctx, c, TrendsSports, 20, &TrendsOptions{Attempts: -1}); err != nil || fx.Count("GenericTimelineById") != 5 {
		t.Fatalf("%v after %d requests", err, fx.Count("GenericTimelineById"))
	}

	// A hiccup followed by a good answer yields the trends.
	n := 0
	fx.OnFunc("GenericTimelineById", func(fakex.Call) (int, string) {
		if n++; n == 1 {
			return 200, `{"data":{}}`
		}
		return 200, trendsTimelineJSON
	})
	if trends, err = Get(ctx, c, TrendsForYou, 20, nil); err != nil || len(trends) != 3 || n != 2 {
		t.Fatalf("%v, %v after %d requests", trends, err, n)
	}
}

func TestGetExplorePage(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/ExplorePage?", `{"data":{"explore_page":{"body":{"timelines":[{"timeline":{"instructions":[{"entries":[
	 {"entryId":"a","content":{"itemContent":{"itemType":"TimelineTrend","name":"one"}}},
	 {"entryId":"b","content":{"itemContent":{"itemType":"TimelineTweet"}}},
	 {"entryId":"c","content":{}},
	 {"entryId":"d","content":{"itemContent":{"itemType":"TimelineTrend","name":"two"}}}
	]}]}}]}}}}`)
	trends, err := GetExplorePage(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(trends) != 2 || trends[0].Name != "one" || trends[1].Name != "two" {
		t.Fatalf("trends = %v", trends)
	}
	if v := fx.Last("/ExplorePage?").Query["variables"]; v != `{"cursor":""}` {
		t.Errorf("variables = %s", v)
	}
}

func TestPlaceTrends(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("trends/available.json", `[
	 {"name":"Worldwide","placeType":{"code":19,"name":"Supername"},"url":"http://where.yahooapis.com/v1/place/1","parentid":0,"country":"","woeid":1,"countryCode":null},
	 {"name":"Tokyo","placeType":{"code":7,"name":"Town"},"url":"u","parentid":23424856,"country":"Japan","woeid":1118370,"countryCode":"JP"}]`)
	fx.On("trends/place.json", `[{"trends":[
	  {"name":"#golang","url":"http://x.com/search?q=%23golang","promoted_content":null,"query":"%23golang","tweet_volume":12345},
	  {"name":"quiet","url":"u","promoted_content":null,"query":"quiet","tweet_volume":null}],
	 "as_of":"2026-01-02T03:04:05Z","created_at":"2026-01-02T03:00:00Z","locations":[{"name":"Tokyo","woeid":1118370}]}]`)

	locs, err := GetLocations(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(locs) != 2 || locs[0].WOEID != 1 || locs[0].CountryCode != "" {
		t.Fatalf("locations = %v", locs)
	}
	tokyo := locs[1]
	if tokyo.Name != "Tokyo" || tokyo.Country != "Japan" || tokyo.CountryCode != "JP" || tokyo.ParentID != 23424856 ||
		tokyo.PlaceType.Code != 7 || tokyo.PlaceType.Name != "Town" || tokyo.String() != `<Location name="Tokyo" woeid=1118370>` {
		t.Errorf("bad location: %+v", tokyo)
	}

	pt, err := tokyo.GetTrends(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("trends/place.json").Query; q["id"] != "1118370" {
		t.Errorf("query = %v", q)
	}
	if len(pt.Trends) != 2 || pt.AsOf != "2026-01-02T03:04:05Z" || pt.CreatedAt != "2026-01-02T03:00:00Z" ||
		len(pt.Locations) != 1 || pt.Locations[0].WOEID != 1118370 || pt.Locations[0].Name != "Tokyo" {
		t.Fatalf("bad place trends: %+v", pt)
	}
	if tr := pt.Trends[0]; tr.Name != "#golang" || tr.Query != "%23golang" || tr.TweetVolume != 12345 ||
		tr.URL != "http://x.com/search?q=%23golang" || tr.PromotedContent != nil {
		t.Errorf("bad trend: %+v", tr)
	}
	if pt.Trends[1].TweetVolume != 0 {
		t.Errorf("a withheld volume reads 0, got %d", pt.Trends[1].TweetVolume)
	}

	fx.On("trends/place.json", `[]`)
	if _, err = GetPlaceTrends(ctx, c, 1); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err = (&Location{WOEID: 1}).GetTrends(ctx); err == nil {
		t.Error("want an error from a detached location")
	}
}
