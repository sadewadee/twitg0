package geo

import (
	"context"
	"errors"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

const geoPlaceJSON = `{"id":"df51dec6f4ee2b2c","name":"Presidio","full_name":"Presidio, San Francisco","country":"United States",
 "country_code":"US","url":"https://api.x.com/1.1/geo/id/df51dec6f4ee2b2c.json","place_type":"neighborhood",
 "attributes":{},"bounding_box":{"type":"Polygon","coordinates":[]},"centroid":[-122.46598425785236,37.79989625],
 "contained_within":[{"id":"5a110d312052166f","name":"San Francisco","place_type":"city"}]}`

func TestGeoSearch(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("geo/reverse_geocode.json", `{"result":{"places":[`+geoPlaceJSON+`,"junk"]},"query":{}}`)
	fx.On("geo/search.json", `{"result":{"places":[`+geoPlaceJSON+`]}}`)

	places, err := Reverse(ctx, c, 37.7821120598956, -122.400612831116, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(places) != 1 {
		t.Fatalf("places = %v", places)
	}
	p := places[0]
	if p.ID != "df51dec6f4ee2b2c" || p.FullName != "Presidio, San Francisco" || p.CountryCode != "US" || p.PlaceType != "neighborhood" ||
		len(p.Centroid) != 2 || p.Centroid[1] != 37.79989625 || len(p.ContainedWithin) != 1 || p.ContainedWithin[0].Name != "San Francisco" {
		t.Errorf("bad place: %+v", p)
	}
	q := fx.Last("geo/reverse_geocode.json").Query
	if q["lat"] != "37.7821120598956" || q["long"] != "-122.400612831116" || len(q) != 2 {
		t.Errorf("query = %v", q)
	}

	_, err = Reverse(ctx, c, 0, 0, &ReverseGeocodeOptions{Accuracy: "500ft", Granularity: "city", MaxResults: 3})
	if err != nil {
		t.Fatal(err)
	}
	q = fx.Last("geo/reverse_geocode.json").Query
	if q["lat"] != "0" || q["long"] != "0" || q["accuracy"] != "500ft" || q["granularity"] != "city" || q["max_results"] != "3" {
		t.Errorf("query = %v", q)
	}

	if places, err = Search(ctx, c, SearchGeoOptions{Query: "Tokyo Tower", IP: "74.125.19.104", MaxResults: 5}); err != nil || len(places) != 1 {
		t.Fatalf("%v, %v", places, err)
	}
	q = fx.Last("geo/search.json").Query
	if q["query"] != "Tokyo Tower" || q["ip"] != "74.125.19.104" || q["max_results"] != "5" || len(q) != 3 {
		t.Errorf("query = %v", q)
	}
	if _, err = Search(ctx, c, SearchGeoOptions{Point: &GeoPoint{Lat: 35.5, Long: 139.75}, Granularity: "admin"}); err != nil {
		t.Fatal(err)
	}
	q = fx.Last("geo/search.json").Query
	if q["lat"] != "35.5" || q["long"] != "139.75" || q["granularity"] != "admin" || len(q) != 3 {
		t.Errorf("query = %v", q)
	}
}

func TestGeoErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	// Code 6 is "no data for this coordinate": an empty result.
	fx.On("geo/reverse_geocode.json", `{"errors":[{"code":6,"message":"No data available for the given coordinate."}]}`)
	if places, err := Reverse(ctx, c, 1, 2, nil); err != nil || len(places) != 0 {
		t.Fatalf("%v, %v", places, err)
	}
	fx.On("geo/search.json", `{"errors":[{"code":12,"message":"Invalid parameters."}]}`)
	_, err := Search(ctx, c, SearchGeoOptions{})
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrTwitter) || apiErr.Code != 12 || apiErr.Message != "Invalid parameters." {
		t.Fatalf("want ErrTwitter code 12, got %v", err)
	}
	fx.On("geo/search.json", `{}`)
	if places, err := Search(ctx, c, SearchGeoOptions{Query: "x"}); err != nil || len(places) != 0 {
		t.Fatalf("%v, %v", places, err)
	}
}

func TestGetPlace(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("geo/id/df51dec6f4ee2b2c.json", geoPlaceJSON)

	p, err := GetPlace(ctx, c, "df51dec6f4ee2b2c")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Presidio" || p.Country != "United States" {
		t.Fatalf("bad place: %+v", p)
	}

	// Update refreshes a partial place, like the ones nested in tweets.
	partial := Parse(c, map[string]any{"id": "df51dec6f4ee2b2c"})
	if err = partial.Update(ctx); err != nil {
		t.Fatal(err)
	}
	if partial.Name != "Presidio" || len(partial.ContainedWithin) != 1 || partial.client != c {
		t.Errorf("not refreshed: %+v", partial)
	}

	if _, err = GetPlace(ctx, c, ""); err == nil {
		t.Error("want an error for an empty id")
	}
	if err = (&Place{ID: "x"}).Update(ctx); err == nil {
		t.Error("want an error from a detached place")
	}
	fx.OnStatus("geo/id/nope.json", 404, `{"errors":[{"code":34,"message":"Sorry, that page does not exist."}]}`)
	if _, err = GetPlace(ctx, c, "nope"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}
