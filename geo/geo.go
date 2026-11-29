package geo

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// GeoPoint is a coordinate in decimal degrees, see GeoQuery.
type GeoPoint struct {
	Lat  float64
	Long float64
}

// geoFloat renders a coordinate the way twifork's HTTP client puts a float on
// the wire: shortest form, always with a fractional part ("35.0").
func geoFloat(f float64) string {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if strings.ContainsAny(s, ".eIN") {
		return s
	}
	return s + ".0"
}

func geoSetPoint(q url.Values, lat, long float64) {
	q.Set("lat", geoFloat(lat))
	q.Set("long", geoFloat(long))
}

// geoSetOptional adds the query parameters the geo endpoints share, leaving
// out the ones not given.
func geoSetOptional(q url.Values, granularity string, maxResults int) {
	if granularity != "" {
		q.Set("granularity", granularity)
	}
	if maxResults > 0 {
		q.Set("max_results", strconv.Itoa(maxResults))
	}
}

// ReverseGeocodeOptions narrows Reverse. The zero value of a field
// leaves the parameter out.
type ReverseGeocodeOptions struct {
	// Accuracy hints at the region to search: a radius in meters ("500"),
	// or in feet with an "ft" suffix.
	Accuracy string
	// Granularity is the minimal place type to return: "neighborhood",
	// "city", "admin" or "country".
	Granularity string
	// MaxResults hints at the number of places to return.
	MaxResults int
}

// Reverse finds up to 20 places around a coordinate in decimal
// degrees. opts may be nil.
func Reverse(ctx context.Context, c *twitg0.Client, lat, long float64, opts *ReverseGeocodeOptions) ([]*Place, error) {
	q := url.Values{}
	geoSetPoint(q, lat, long)
	if opts != nil {
		if opts.Accuracy != "" {
			q.Set("accuracy", opts.Accuracy)
		}
		geoSetOptional(q, opts.Granularity, opts.MaxResults)
	}
	resp, _, err := core.From(c).Get(ctx, api.V11ReverseGeocode, &core.Call{Query: q})
	if err != nil {
		return nil, err
	}
	return geoPlaces(c, resp)
}

// GeoQuery says what Search looks for; give at least one of Point, Query and
// IP.
type GeoQuery struct {
	// Point is the coordinate to search around.
	Point *GeoPoint
	// Query is free-form text to match, best suited for finding nearby
	// places by name.
	Query string
	// IP is an address to geolocate the search from.
	IP string
	// Granularity is the minimal place type to return: "neighborhood",
	// "city", "admin" or "country".
	Granularity string
	// MaxResults hints at the number of places to return.
	MaxResults int
}

// Search searches for places that can be attached to a tweet.
func Search(ctx context.Context, c *twitg0.Client, query GeoQuery) ([]*Place, error) {
	q := url.Values{}
	if query.Point != nil {
		geoSetPoint(q, query.Point.Lat, query.Point.Long)
	}
	if query.Query != "" {
		q.Set("query", query.Query)
	}
	if query.IP != "" {
		q.Set("ip", query.IP)
	}
	geoSetOptional(q, query.Granularity, query.MaxResults)
	resp, _, err := core.From(c).Get(ctx, api.V11SearchGeo, &core.Call{Query: q})
	if err != nil {
		return nil, err
	}
	return geoPlaces(c, resp)
}

// geoPlaces reads the places out of a geo search response.
func geoPlaces(c *twitg0.Client, resp any) ([]*Place, error) {
	// Code 6 only says X has no data for the given coordinate, which is an
	// empty result rather than a failure.
	if e := jsonx.Map(resp, "errors", 0); e != nil && jsonx.Int(e, "code") != 6 {
		return nil, &twitg0.APIError{Kind: twitg0.ErrTwitter, Code: int(jsonx.Int(e, "code")), Message: jsonx.Str(e, "message")}
	}
	var places []*Place
	for _, p := range jsonx.Slice(resp, "result", "places") {
		if m, ok := p.(map[string]any); ok {
			places = append(places, Parse(c, m))
		}
	}
	return places, nil
}

// GetPlace fetches a place by id.
func GetPlace(ctx context.Context, c *twitg0.Client, id string) (*Place, error) {
	resp, _, err := core.From(c).Get(ctx, fmt.Sprintf(api.V11GetPlace, url.PathEscape(id)), nil)
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp)
	if data == nil {
		return nil, core.NewErr(twitg0.ErrNotFound, "no place with id %s", id)
	}
	return Parse(c, data), nil
}

// Update re-fetches the place and refreshes its fields in place.
func (p *Place) Update(ctx context.Context) error {
	if p.client == nil {
		return errors.New("twitg0: this object is not attached to a client")
	}
	fresh, err := GetPlace(ctx, p.client, p.ID)
	if err != nil {
		return err
	}
	*p = *fresh
	return nil
}

// Place is a geographical place.
type Place struct {
	ID              string
	Name            string
	FullName        string
	Country         string
	CountryCode     string // ISO 3166-1 alpha-2
	URL             string
	PlaceType       string
	Attributes      map[string]any
	BoundingBox     map[string]any
	Centroid        []float64 // longitude, latitude as X sends them
	ContainedWithin []*Place

	client *twitg0.Client
}

// Parse builds a Place from a place object as X sends it.
func Parse(c *twitg0.Client, data map[string]any) *Place {
	p := &Place{
		client:      c,
		ID:          jsonx.Str(data, "id"),
		Name:        jsonx.Str(data, "name"),
		FullName:    jsonx.Str(data, "full_name"),
		Country:     jsonx.Str(data, "country"),
		CountryCode: jsonx.Str(data, "country_code"),
		URL:         jsonx.Str(data, "url"),
		PlaceType:   jsonx.Str(data, "place_type"),
		Attributes:  jsonx.Map(data, "attributes"),
		BoundingBox: jsonx.Map(data, "bounding_box"),
	}
	for i := range jsonx.Slice(data, "centroid") {
		f, _ := strconv.ParseFloat(jsonx.Str(data, "centroid", i), 64)
		p.Centroid = append(p.Centroid, f)
	}
	for _, in := range jsonx.Slice(data, "contained_within") {
		if m, ok := in.(map[string]any); ok {
			p.ContainedWithin = append(p.ContainedWithin, Parse(c, m))
		}
	}
	return p
}
