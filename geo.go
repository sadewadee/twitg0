package twitg0

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// GeoPoint is a coordinate in decimal degrees, see SearchGeoOptions.
type GeoPoint struct {
	Lat  float64
	Long float64
}

func geoSetPoint(q url.Values, lat, long float64) {
	q.Set("lat", strconv.FormatFloat(lat, 'f', -1, 64))
	q.Set("long", strconv.FormatFloat(long, 'f', -1, 64))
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

// ReverseGeocodeOptions narrows ReverseGeocode. The zero value of a field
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

// ReverseGeocode finds up to 20 places around a coordinate in decimal
// degrees. opts may be nil.
func (c *Client) ReverseGeocode(ctx context.Context, lat, long float64, opts *ReverseGeocodeOptions) ([]*Place, error) {
	q := url.Values{}
	geoSetPoint(q, lat, long)
	if opts != nil {
		if opts.Accuracy != "" {
			q.Set("accuracy", opts.Accuracy)
		}
		geoSetOptional(q, opts.Granularity, opts.MaxResults)
	}
	resp, _, err := c.get(ctx, v11ReverseGeocode, &call{Query: q})
	if err != nil {
		return nil, err
	}
	return c.geoPlaces(resp)
}

// SearchGeoOptions says what SearchGeo looks for; give at least one of
// Point, Query and IP.
type SearchGeoOptions struct {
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

// SearchGeo searches for places that can be attached to a tweet.
func (c *Client) SearchGeo(ctx context.Context, opts SearchGeoOptions) ([]*Place, error) {
	q := url.Values{}
	if opts.Point != nil {
		geoSetPoint(q, opts.Point.Lat, opts.Point.Long)
	}
	if opts.Query != "" {
		q.Set("query", opts.Query)
	}
	if opts.IP != "" {
		q.Set("ip", opts.IP)
	}
	geoSetOptional(q, opts.Granularity, opts.MaxResults)
	resp, _, err := c.get(ctx, v11SearchGeo, &call{Query: q})
	if err != nil {
		return nil, err
	}
	return c.geoPlaces(resp)
}

// geoPlaces reads the places out of a geo search response.
func (c *Client) geoPlaces(resp any) ([]*Place, error) {
	// Code 6 only says X has no data for the given coordinate, which is an
	// empty result rather than a failure.
	if e := getMap(resp, "errors", 0); e != nil && getInt(e, "code") != 6 {
		return nil, &APIError{Kind: ErrTwitter, Code: int(getInt(e, "code")), Message: getStr(e, "message")}
	}
	var places []*Place
	for _, p := range getSlice(resp, "result", "places") {
		if m, ok := p.(map[string]any); ok {
			places = append(places, newPlace(c, m))
		}
	}
	return places, nil
}

// GetPlace fetches a place by id.
func (c *Client) GetPlace(ctx context.Context, id string) (*Place, error) {
	if id == "" {
		return nil, fmt.Errorf("twitg0: a place id is required")
	}
	resp, _, err := c.get(ctx, fmt.Sprintf(v11GetPlace, url.PathEscape(id)), nil)
	if err != nil {
		return nil, err
	}
	data := getMap(resp)
	if data == nil {
		return nil, newErr(ErrNotFound, "no place with id %s", id)
	}
	return newPlace(c, data), nil
}

// Update re-fetches the place and refreshes its fields in place.
func (p *Place) Update(ctx context.Context) error {
	if p.client == nil {
		return errors.New("twitg0: this object is not attached to a client")
	}
	fresh, err := p.client.GetPlace(ctx, p.ID)
	if err != nil {
		return err
	}
	*p = *fresh
	return nil
}
