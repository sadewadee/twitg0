package trends

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// TrendCategory selects the tab Get reads.
type TrendCategory string

const (
	TrendsTrending      TrendCategory = "trending"
	TrendsForYou        TrendCategory = "for-you"
	TrendsNews          TrendCategory = "news"
	TrendsSports        TrendCategory = "sports"
	TrendsEntertainment TrendCategory = "entertainment"
)

// Trend is a trending topic of the Explore tabs.
type Trend struct {
	Name string
	// TweetsCount is the activity line as X words it, e.g. "12.3K posts";
	// "" when X shows none.
	TweetsCount string
	// DomainContext is the heading above the trend, e.g. "Trending in Japan".
	DomainContext string
	// GroupedTrends are the names of the trends grouped under this one.
	GroupedTrends []string

	// Raw is the payload the trend was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func newTrend(c *twitg0.Client, data map[string]any) *Trend {
	t := &Trend{
		client:        c,
		Raw:           data,
		Name:          jsonx.Str(data, "name"),
		TweetsCount:   jsonx.Str(data, "trend_metadata", "meta_description"),
		DomainContext: jsonx.Str(data, "trend_metadata", "domain_context"),
	}
	for i := range jsonx.Slice(data, "grouped_trends") {
		t.GroupedTrends = append(t.GroupedTrends, jsonx.Str(data, "grouped_trends", i, "name"))
	}
	return t
}

func (t *Trend) String() string { return `<Trend name="` + t.Name + `">` }

// trendsFromItems keeps the trend items out of a list of timeline
// itemContent objects.
func trendsFromItems(c *twitg0.Client, items []any) []*Trend {
	var trends []*Trend
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && jsonx.Str(m, "itemType") == "TimelineTrend" {
			trends = append(trends, newTrend(c, m))
		}
	}
	return trends
}

// TrendsOptions tunes Get. The zero value is the default.
type TrendsOptions struct {
	// Attempts is how many requests Get may make while X answers
	// without any trend; 0 means the default of 3 and 1 (or less) turns
	// retrying off, like twifork's retry flag.
	Attempts int
	// ExtraVariables are added on top of the request variables. Typically
	// {"candidate_source": "trends"} when the call finds nothing otherwise.
	ExtraVariables map[string]any
}

const trendsDefaultAttempts = 3

// Get fetches the trending topics of a category, at most count of them; a
// count of 0 asks for 20. opts may be nil. A category X has no tab for yields
// no trends and no error, and costs no request.
func Get(ctx context.Context, c *twitg0.Client, category TrendCategory, count int, opts *TrendsOptions) ([]*Trend, error) {
	timelineID, ok := api.TimelineIDs[strings.ToLower(string(category))]
	if !ok {
		return nil, nil
	}
	count = core.CountOr(count, 20)
	if opts == nil {
		opts = &TrendsOptions{}
	}
	// A hiccup on X's side can drop the trend entries, so an empty answer
	// gets a couple more tries. The tries are counted: a category that never
	// yields trends would otherwise loop until X rate-limits the account.
	attempts := opts.Attempts
	switch {
	case attempts == 0:
		attempts = trendsDefaultAttempts
	case attempts < 0:
		attempts = 1
	}
	v := core.Merge(core.Vars{"timelineId": timelineID, "count": count}, opts.ExtraVariables)
	for ; attempts > 0; attempts-- {
		resp, _, err := core.From(c).GQLGet(ctx, api.GQLGenericTimelineById, v, api.GenericTimelineFeatures, nil)
		if err != nil {
			return nil, err
		}
		// The News / Sports / Entertainment tabs do not put trends at the
		// top level: X wraps them in a `stories-*` module. Collect both
		// shapes.
		var items []any
		for _, entry := range jsonx.FindFirstSlice(resp, "entries") {
			id := jsonx.Str(entry, "entryId")
			switch {
			case strings.HasPrefix(id, "trend"):
				items = append(items, jsonx.Dig(entry, "content", "itemContent"))
			case strings.HasPrefix(id, "stories"):
				for _, it := range jsonx.Slice(entry, "content", "items") {
					items = append(items, jsonx.Dig(it, "item", "itemContent"))
				}
			}
		}
		if trends := trendsFromItems(c, items); len(trends) > 0 {
			// Trends have no cursor, so honouring count is a plain trim - X
			// hands back 30 regardless of what was requested.
			head, _ := jsonx.Limited(trends, count)
			return head, nil
		}
	}
	return nil, nil
}

// GetExplorePage fetches the trends shown on the Explore page.
func GetExplorePage(ctx context.Context, c *twitg0.Client) ([]*Trend, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLExplorePage, core.Vars{"cursor": ""}, api.ExplorePageFeatures, nil)
	if err != nil {
		return nil, err
	}
	var items []any
	for _, entry := range jsonx.FindFirstSlice(resp, "entries") {
		items = append(items, jsonx.Dig(entry, "content", "itemContent"))
	}
	return trendsFromItems(c, items), nil
}

// Location is a place X publishes trends for. See
// GetLocations.
type Location struct {
	WOEID       int // "where on earth" id, what GetPlaceTrends takes
	Name        string
	Country     string
	CountryCode string
	ParentID    int // WOEID of the enclosing location
	PlaceType   LocationPlaceType
	URL         string

	// Raw is the payload the location was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

// LocationPlaceType says what kind of place a Location is.
type LocationPlaceType struct {
	Code int
	Name string // e.g. "Town", "Country", "Supername"
}

func newLocation(c *twitg0.Client, data map[string]any) *Location {
	return &Location{
		client:      c,
		Raw:         data,
		WOEID:       int(jsonx.Int(data, "woeid")),
		Name:        jsonx.Str(data, "name"),
		Country:     jsonx.Str(data, "country"),
		CountryCode: jsonx.Str(data, "countryCode"),
		ParentID:    int(jsonx.Int(data, "parentid")),
		PlaceType: LocationPlaceType{
			Code: int(jsonx.Int(data, "placeType", "code")),
			Name: jsonx.Str(data, "placeType", "name"),
		},
		URL: jsonx.Str(data, "url"),
	}
}

func (l *Location) String() string {
	return `<Location name="` + l.Name + `" woeid=` + strconv.Itoa(l.WOEID) + `>`
}

// Get fetches the trending topics of this location.
func (l *Location) GetTrends(ctx context.Context) (*PlaceTrends, error) {
	if l.client == nil {
		return nil, errors.New("twitg0: this object is not attached to a client")
	}
	return GetPlaceTrends(ctx, l.client, l.WOEID)
}

// PlaceTrend is a trending topic of a location.
type PlaceTrend struct {
	Name  string
	URL   string // search page of the trend
	Query string // url-encoded search query of the trend
	// TweetVolume is the number of tweets over the last 24 hours, 0 when X
	// does not report it.
	TweetVolume     int
	PromotedContent any

	// Raw is the payload the trend was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func (t *PlaceTrend) String() string { return `<PlaceTrend name="` + t.Name + `">` }

// PlaceTrends is the trend list of a location at a point in time.
type PlaceTrends struct {
	Trends    []*PlaceTrend
	AsOf      string // when the list was requested, RFC 3339
	CreatedAt string // when X computed the list, RFC 3339
	// Locations are the places the list is for.
	Locations []TrendLocation

	// Raw is the payload the list was built from.
	Raw map[string]any `json:"-"`
}

// TrendLocation names a place a PlaceTrends list is for. X sends nothing more
// than this with the list; GetLocations has the full Location.
type TrendLocation struct {
	Name  string
	WOEID int
}

// GetLocations lists the locations X publishes trends for.
func GetLocations(ctx context.Context, c *twitg0.Client) ([]*Location, error) {
	resp, _, err := core.From(c).Get(ctx, api.V11AvailableTrends, nil)
	if err != nil {
		return nil, err
	}
	var out []*Location
	for _, l := range jsonx.Slice(resp) {
		if m, ok := l.(map[string]any); ok {
			out = append(out, newLocation(c, m))
		}
	}
	return out, nil
}

// GetPlaceTrends fetches the top 50 trending topics of a location. woeid
// comes from GetLocations; 1 is worldwide. It returns ErrNotFound when X has
// no trends for the location.
func GetPlaceTrends(ctx context.Context, c *twitg0.Client, woeid int) (*PlaceTrends, error) {
	resp, _, err := core.From(c).Get(ctx, api.V11PlaceTrends, &core.Call{Query: url.Values{"id": {strconv.Itoa(woeid)}}})
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp, 0)
	if data == nil {
		return nil, core.NewErr(twitg0.ErrNotFound, "no trends available for that location")
	}
	pt := &PlaceTrends{Raw: data, AsOf: jsonx.Str(data, "as_of"), CreatedAt: jsonx.Str(data, "created_at")}
	for _, t := range jsonx.Slice(data, "trends") {
		if m, ok := t.(map[string]any); ok {
			pt.Trends = append(pt.Trends, &PlaceTrend{
				client: c, Raw: m,
				Name:            jsonx.Str(m, "name"),
				URL:             jsonx.Str(m, "url"),
				Query:           jsonx.Str(m, "query"),
				TweetVolume:     int(jsonx.Int(m, "tweet_volume")),
				PromotedContent: m["promoted_content"],
			})
		}
	}
	for _, l := range jsonx.Slice(data, "locations") {
		pt.Locations = append(pt.Locations, TrendLocation{Name: jsonx.Str(l, "name"), WOEID: int(jsonx.Int(l, "woeid"))})
	}
	return pt, nil
}
