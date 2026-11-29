package users

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

func TestUpdateProfile(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("account/update_profile.json", `{"id_str":"42","screen_name":"gopher","description":"Hello","location":""}`)

	bio, empty := "Hello", ""
	u, err := UpdateProfile(ctx, c, ProfileUpdate{Description: &bio, Location: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "42" || u.Description != "Hello" {
		t.Fatalf("bad user: %+v", u)
	}
	call := fx.Last("account/update_profile.json")
	form, err := url.ParseQuery(call.Body)
	if err != nil {
		t.Fatal(err)
	}
	// A cleared field goes out empty; an untouched one does not go out.
	_, hasLocation := form["location"]
	_, hasName := form["name"]
	if call.Method != "POST" || form.Get("displayNameMaxLength") != "50" || form.Get("description") != "Hello" ||
		!hasLocation || form.Get("location") != "" || hasName || len(form) != 3 {
		t.Errorf("form = %v", form)
	}
	if got := call.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Errorf("content type = %q", got)
	}

	if _, err = UpdateProfile(ctx, c, ProfileUpdate{}); err == nil {
		t.Error("want an error when nothing is updated")
	}
	// The limit counts characters, not bytes.
	ok, long := strings.Repeat("é", 50), strings.Repeat("é", 51)
	if _, err = UpdateProfile(ctx, c, ProfileUpdate{Name: &long}); err == nil {
		t.Error("want an error for a 51 character name")
	}
	if _, err = UpdateProfile(ctx, c, ProfileUpdate{Name: &ok}); err != nil {
		t.Errorf("50 character name: %v", err)
	}
	if n := fx.Count("account/update_profile.json"); n != 2 {
		t.Errorf("rejected updates must not be sent: %d requests", n)
	}
}

func TestGetAboutAccount(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("AboutAccountQuery", `{"data":{"user_result_by_screen_name":{"result":{"about_profile":
	 {"account_based_in":"United States","source":"Web","username_changes":{"count":"2"}}}}}}`)
	about, err := GetAboutAccount(ctx, c, "nike")
	if err != nil {
		t.Fatal(err)
	}
	if about["account_based_in"] != "United States" || jsonx.Str(about, "username_changes", "count") != "2" {
		t.Fatalf("about = %v", about)
	}
	call := fx.Last("AboutAccountQuery")
	if call.Query["variables"] != `{"screenName":"nike"}` {
		t.Errorf("variables = %s", call.Query["variables"])
	}
	if _, sent := call.Query["features"]; sent {
		t.Error("the query takes no features")
	}

	// A resolved account with an empty panel is not an error ...
	fx.On("AboutAccountQuery", `{"data":{"user_result_by_screen_name":{"result":{}}}}`)
	if about, err = GetAboutAccount(ctx, c, "nike"); err != nil || about == nil || len(about) != 0 {
		t.Fatalf("empty panel: %v, %v", about, err)
	}
	fx.On("AboutAccountQuery", `{"data":{"user_result_by_screen_name":null}}`)
	if about, err = GetAboutAccount(ctx, c, "nike"); err != nil || len(about) != 0 {
		t.Fatalf("null result: %v, %v", about, err)
	}
	// ... an unresolvable handle is.
	fx.On("AboutAccountQuery", `{"data":{}}`)
	if _, err = GetAboutAccount(ctx, c, "nobody"); !errors.Is(err, twitg0.ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

func TestGetUserSpotlights(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("ProfileSpotlightsQuery", `{"data":{"user_result_by_screen_name":{"result":{"profilemodules":{"v1":[
	 {"profile_module":{"__typename":"CommunitiesModule"}},"junk",{"profile_module":{"__typename":"ShopModule"}}]}}}}}`)
	mods, err := GetSpotlights(ctx, c, "nike")
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 2 || jsonx.Str(mods[1], "profile_module", "__typename") != "ShopModule" {
		t.Fatalf("modules = %v", mods)
	}
	if v := fx.Last("ProfileSpotlightsQuery").Query["variables"]; v != `{"screen_name":"nike"}` {
		t.Errorf("variables = %s", v)
	}

	fx.On("ProfileSpotlightsQuery", `{"data":{"user_result_by_screen_name":{"result":{"profilemodules":{}}}}}`)
	if mods, err = GetSpotlights(ctx, c, "nike"); err != nil || mods == nil || len(mods) != 0 {
		t.Fatalf("no modules: %v, %v", mods, err)
	}
	fx.On("ProfileSpotlightsQuery", `{}`)
	if _, err = GetSpotlights(ctx, c, "nobody"); !errors.Is(err, twitg0.ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}
