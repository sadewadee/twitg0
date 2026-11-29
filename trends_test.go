package twitg0

import (
	"context"
	"errors"
	"strings"
	"testing"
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
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("GenericTimelineById", trendsTimelineJSON)

	trends, err := c.GetTrends(ctx, TrendsNews, 0, &TrendsOptions{ExtraVariables: map[string]any{"candidate_source": "trends"}})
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
	v := fx.last("GenericTimelineById").Query["variables"]
	if !strings.Contains(v, `"timelineId":"`+timelineIDs["news"]+`"`) || !strings.Contains(v, `"candidate_source":"trends"`) {
		t.Errorf("variables = %s", v)
	}

	// X hands back its own number of trends; count trims.
	if _, err = c.GetTrends(ctx, TrendsNews, 0, nil); err != nil || !strings.Contains(fx.last("GenericTimelineById").Query["variables"], `"count":20`) {
		t.Errorf("count 0 must send the default 20: %v", err)
	}
	if trends, err = c.GetTrends(ctx, "Trending", 2, nil); err != nil || len(trends) != 2 {
		t.Fatalf("trimmed trends = %v, %v", trends, err)
	}
	if v = fx.last("GenericTimelineById").Query["variables"]; !strings.Contains(v, `"timelineId":"`+timelineIDs["trending"]+`"`) || !strings.Contains(v, `"count":2`) {
		t.Errorf("variables = %s", v)
	}

	// An unknown category is an empty answer, as in the original, and costs
	// no request.
	before := len(fx.calls)
	if trends, err = c.GetTrends(ctx, "politics", 20, nil); err != nil || len(trends) != 0 || len(fx.calls) != before {
		t.Errorf("unknown category: %v, %v, %d requests", trends, err, len(fx.calls)-before)
	}
}

func TestGetTrendsRetries(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("GenericTimelineById", `{"data":{"timeline":{"timeline":{"instructions":[]}}}}`)

	// An empty answer is retried a bounded number of times, then accepted.
	trends, err := c.GetTrends(ctx, TrendsSports, 20, nil)
	if err != nil || len(trends) != 0 || fx.count("GenericTimelineById") != 3 {
		t.Fatalf("%v, %v after %d requests", trends, err, fx.count("GenericTimelineById"))
	}
	if _, err = c.GetTrends(ctx, TrendsSports, 20, &TrendsOptions{Attempts: 1}); err != nil || fx.count("GenericTimelineById") != 4 {
		t.Fatalf("%v after %d requests", err, fx.count("GenericTimelineById"))
	}

	// A hiccup followed by a good answer yields the trends.
	n := 0
	fx.onFunc("GenericTimelineById", func(fakeCall) (int, string) {
		if n++; n == 1 {
			return 200, `{"data":{}}`
		}
		return 200, trendsTimelineJSON
	})
	if trends, err = c.GetTrends(ctx, TrendsForYou, 20, nil); err != nil || len(trends) != 3 || n != 2 {
		t.Fatalf("%v, %v after %d requests", trends, err, n)
	}
}

func TestGetExplorePage(t *testing.T) {
	c, fx := newTestClient(t)
	fx.on("/ExplorePage?", `{"data":{"explore_page":{"body":{"timelines":[{"timeline":{"instructions":[{"entries":[
	 {"entryId":"a","content":{"itemContent":{"itemType":"TimelineTrend","name":"one"}}},
	 {"entryId":"b","content":{"itemContent":{"itemType":"TimelineTweet"}}},
	 {"entryId":"c","content":{}},
	 {"entryId":"d","content":{"itemContent":{"itemType":"TimelineTrend","name":"two"}}}
	]}]}}]}}}}`)
	trends, err := c.GetExplorePage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(trends) != 2 || trends[0].Name != "one" || trends[1].Name != "two" {
		t.Fatalf("trends = %v", trends)
	}
	if v := fx.last("/ExplorePage?").Query["variables"]; v != `{"cursor":""}` {
		t.Errorf("variables = %s", v)
	}
}

func TestPlaceTrends(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("trends/available.json", `[
	 {"name":"Worldwide","placeType":{"code":19,"name":"Supername"},"url":"http://where.yahooapis.com/v1/place/1","parentid":0,"country":"","woeid":1,"countryCode":null},
	 {"name":"Tokyo","placeType":{"code":7,"name":"Town"},"url":"u","parentid":23424856,"country":"Japan","woeid":1118370,"countryCode":"JP"}]`)
	fx.on("trends/place.json", `[{"trends":[
	  {"name":"#golang","url":"http://x.com/search?q=%23golang","promoted_content":null,"query":"%23golang","tweet_volume":12345},
	  {"name":"quiet","url":"u","promoted_content":null,"query":"quiet","tweet_volume":null}],
	 "as_of":"2026-01-02T03:04:05Z","created_at":"2026-01-02T03:00:00Z","locations":[{"name":"Tokyo","woeid":1118370}]}]`)

	locs, err := c.GetAvailableLocations(ctx)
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
	if q := fx.last("trends/place.json").Query; q["id"] != "1118370" {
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

	fx.on("trends/place.json", `[]`)
	if _, err = c.GetPlaceTrends(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err = (&Location{WOEID: 1}).GetTrends(ctx); err == nil {
		t.Error("want an error from a detached location")
	}
}
