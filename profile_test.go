package twitg0

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestUpdateProfile(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("account/update_profile.json", `{"id_str":"42","screen_name":"gopher","description":"Hello","location":""}`)

	bio, empty := "Hello", ""
	u, err := c.UpdateProfile(ctx, ProfileUpdate{Description: &bio, Location: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "42" || u.Description != "Hello" {
		t.Fatalf("bad user: %+v", u)
	}
	call := fx.last("account/update_profile.json")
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

	if _, err = c.UpdateProfile(ctx, ProfileUpdate{}); err == nil {
		t.Error("want an error when nothing is updated")
	}
	// The limit counts characters, not bytes.
	ok, long := strings.Repeat("é", 50), strings.Repeat("é", 51)
	if _, err = c.UpdateProfile(ctx, ProfileUpdate{Name: &long}); err == nil {
		t.Error("want an error for a 51 character name")
	}
	if _, err = c.UpdateProfile(ctx, ProfileUpdate{Name: &ok}); err != nil {
		t.Errorf("50 character name: %v", err)
	}
	if n := fx.count("account/update_profile.json"); n != 2 {
		t.Errorf("rejected updates must not be sent: %d requests", n)
	}
}

func TestGetAboutAccount(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("AboutAccountQuery", `{"data":{"user_result_by_screen_name":{"result":{"about_profile":
	 {"account_based_in":"United States","source":"Web","username_changes":{"count":"2"}}}}}}`)
	about, err := c.GetAboutAccount(ctx, "nike")
	if err != nil {
		t.Fatal(err)
	}
	if about["account_based_in"] != "United States" || getStr(about, "username_changes", "count") != "2" {
		t.Fatalf("about = %v", about)
	}
	call := fx.last("AboutAccountQuery")
	if call.Query["variables"] != `{"screenName":"nike"}` {
		t.Errorf("variables = %s", call.Query["variables"])
	}
	if _, sent := call.Query["features"]; sent {
		t.Error("the query takes no features")
	}

	// A resolved account with an empty panel is not an error ...
	fx.on("AboutAccountQuery", `{"data":{"user_result_by_screen_name":{"result":{}}}}`)
	if about, err = c.GetAboutAccount(ctx, "nike"); err != nil || about == nil || len(about) != 0 {
		t.Fatalf("empty panel: %v, %v", about, err)
	}
	fx.on("AboutAccountQuery", `{"data":{"user_result_by_screen_name":null}}`)
	if about, err = c.GetAboutAccount(ctx, "nike"); err != nil || len(about) != 0 {
		t.Fatalf("null result: %v, %v", about, err)
	}
	// ... an unresolvable handle is.
	fx.on("AboutAccountQuery", `{"data":{}}`)
	if _, err = c.GetAboutAccount(ctx, "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

func TestGetUserSpotlights(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("ProfileSpotlightsQuery", `{"data":{"user_result_by_screen_name":{"result":{"profilemodules":{"v1":[
	 {"profile_module":{"__typename":"CommunitiesModule"}},"junk",{"profile_module":{"__typename":"ShopModule"}}]}}}}}`)
	mods, err := c.GetUserSpotlights(ctx, "nike")
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != 2 || getStr(mods[1], "profile_module", "__typename") != "ShopModule" {
		t.Fatalf("modules = %v", mods)
	}
	if v := fx.last("ProfileSpotlightsQuery").Query["variables"]; v != `{"screen_name":"nike"}` {
		t.Errorf("variables = %s", v)
	}

	fx.on("ProfileSpotlightsQuery", `{"data":{"user_result_by_screen_name":{"result":{"profilemodules":{}}}}}`)
	if mods, err = c.GetUserSpotlights(ctx, "nike"); err != nil || mods == nil || len(mods) != 0 {
		t.Fatalf("no modules: %v, %v", mods, err)
	}
	fx.on("ProfileSpotlightsQuery", `{}`)
	if _, err = c.GetUserSpotlights(ctx, "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}
