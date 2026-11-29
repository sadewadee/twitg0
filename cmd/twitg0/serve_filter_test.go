package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
)

// Accounts for the filter tests, each failing at most one condition of
// the full filter below.
var (
	prospect = fakex.UserResultJSON("1", "acme",
		`"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,`+
			`"description":"We sell things. sales [at] acme [dot] example","verified_type":"Business",`+
			`"url":"https://t.co/a","entities":{"url":{"urls":[{"url":"https://t.co/a","expanded_url":"https://acme.example/"}]},`+
			`"description":{"urls":[{"url":"https://t.co/b","expanded_url":"https://shop.acme.example/"}]}}`,
		`,"business_account":{"affiliates_count":3}`)
	fewFollowers = fakex.UserResultJSON("2", "tiny", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":5,"friends_count":1,"description":"x a@b.example","url":"https://t.co/c","verified_type":"Business"`, "")
	manyFollow   = fakex.UserResultJSON("3", "farm", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":5000,"description":"x a@b.example","url":"https://t.co/c","verified_type":"Business"`, "")
	fresh        = fakex.UserResultJSON("4", "fresh", `"created_at":"Mon Jan 01 00:00:00 +0000 2099","followers_count":500,"friends_count":100,"description":"x a@b.example","url":"https://t.co/c","verified_type":"Business"`, "")
	noBio        = fakex.UserResultJSON("5", "nobio", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"url":"https://t.co/c","verified_type":"Business"`, "")
	noSite       = fakex.UserResultJSON("6", "nosite", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"description":"x a@b.example","verified_type":"Business"`, "")
	noEmail      = fakex.UserResultJSON("7", "noemail", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"description":"DM @acme","url":"https://t.co/c","verified_type":"Business"`, "")
	egg          = fakex.UserResultJSON("8", "egg", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"description":"x a@b.example","url":"https://t.co/c","verified_type":"Business","default_profile_image":true`, "")
	bot          = fakex.UserResultJSON("9", "bot", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"description":"x a@b.example","url":"https://t.co/c","verified_type":"Business"`, `,"affiliates_highlighted_label":{"label":{"description":"Automated"}}`)
	person       = fakex.UserResultJSON("10", "person", `"created_at":"Mon Jan 01 00:00:00 +0000 2018","followers_count":500,"friends_count":100,"description":"x a@b.example","url":"https://t.co/c"`, `,"business_account":{}`)
)

func userSearch(results ...string) string {
	var entries []string
	for i, r := range results {
		entries = append(entries, fakex.UserEntryJSON(fmt.Sprintf("user-%d", i), r))
	}
	return fakex.SearchJSON(append(entries, fakex.TweetReadCursorJSON("cursor-bottom-0", "NEXT"))...)
}

// onePage serves body for the first page of a search and ends the results
// after it.
func onePage(t *testing.T, fx *fakex.X, body string) {
	fx.OnFunc("SearchTimeline", func(call fakex.Call) (int, string) {
		if v := fakex.TweetReadVars(t, call); v["cursor"] != nil && v["cursor"] != "" {
			return 200, fakex.SearchJSON()
		}
		return 200, body
	})
}

func screenNames(r apiResponse, author bool) []string {
	var out []string
	items, _ := r.body["items"].([]any)
	for _, it := range items {
		m := it.(map[string]any)
		if author {
			m, _ = m["author"].(map[string]any)
		}
		out = append(out, fmt.Sprint(m["screen_name"]))
	}
	return out
}

func TestServeUserProspectFields(t *testing.T) {
	c, fx := fakex.NewClient(t)
	base := apiServer(t, c, "")
	fx.On("UserByScreenName", `{"data":{"user":{"result":`+prospect+`}}}`)
	r := get(t, base+"/v1/users/acme")
	b := r.body
	if r.status != 200 || b["url"] != "https://t.co/a" || b["website"] != "https://acme.example/" ||
		fmt.Sprint(b["description_urls"]) != "[https://shop.acme.example/]" || fmt.Sprint(b["emails"]) != "[sales@acme.example]" ||
		b["verified_type"] != "Business" || fmt.Sprint(b["business_account"]) != "map[affiliates_count:3]" || b["is_business"] != true ||
		b["default_profile_image"] != false || b["is_automated"] != false || b["protected"] != false {
		t.Fatalf("%d %s", r.status, r.text)
	}

	// Without contact details the lists are empty, not missing.
	fx.On("UserByScreenName", `{"data":{"user":{"result":`+person+`}}}`)
	r = get(t, base+"/v1/users/person")
	if !strings.Contains(r.text, `"description_urls":[]`) || !strings.Contains(r.text, `"emails":["a@b.example"]`) ||
		strings.Contains(r.text, "business_account") || r.body["is_business"] != false || r.body["website"] != "https://t.co/c" {
		t.Fatalf("%s", r.text)
	}

	// The author of a tweet carries them too.
	fx.On("SearchTimeline", fakex.SearchJSON(fakex.TweetByUserEntryJSON("tweet-1", "100", prospect)))
	r = get(t, base+"/v1/search/tweets?q=x")
	author := r.body["items"].([]any)[0].(map[string]any)["author"].(map[string]any)
	if author["website"] != "https://acme.example/" || fmt.Sprint(author["emails"]) != "[sales@acme.example]" {
		t.Fatalf("author: %v", author)
	}
}

func TestServeAccountFilters(t *testing.T) {
	c, fx := fakex.NewClient(t)
	base := apiServer(t, c, "")
	onePage(t, fx, userSearch(prospect, fewFollowers, manyFollow, fresh, noBio, noSite, noEmail, egg, bot, person))

	all := "min_followers=100&max_followers=1000&min_account_age_days=30&min_follow_ratio=2&has_bio=true&has_website=true" +
		"&has_email=true&exclude_default_avatar=true&exclude_automated=true&business_only=true"
	r := get(t, base+"/v1/search/users?q=x&count=1&"+all)
	if r.status != 200 || fmt.Sprint(screenNames(r, false)) != "[acme]" || r.body["filtered_out"] != float64(9) || r.body["next_cursor"] != "NEXT" {
		t.Fatalf("all filters: %d %s", r.status, r.text)
	}

	// Each filter on its own drops exactly the account made to fail it.
	for param, drops := range map[string]string{
		"min_followers=100":           "tiny",
		"max_followers=499":           "acme farm fresh nobio nosite noemail egg bot person",
		"min_account_age_days=30":     "fresh",
		"min_follow_ratio=1":          "farm",
		"has_bio=true":                "nobio",
		"has_website=true":            "nosite",
		"has_email=true":              "nobio noemail",
		"exclude_default_avatar=true": "egg",
		"exclude_automated=true":      "bot",
		"business_only=true":          "person",
	} {
		r := get(t, base+"/v1/search/users?q=x&count=20&"+param)
		kept := " " + strings.Join(screenNames(r, false), " ") + " "
		n := 0
		for _, name := range strings.Fields(drops) {
			n++
			if strings.Contains(kept, " "+name+" ") {
				t.Errorf("%s kept %s: %s", param, name, kept)
			}
		}
		if r.status != 200 || len(screenNames(r, false)) != 10-n || r.body["filtered_out"] != float64(n) {
			t.Errorf("%s: %d kept %s, filtered_out %v", param, r.status, kept, r.body["filtered_out"])
		}
	}

	// Without filters nothing changes: no filtered_out.
	if r := get(t, base+"/v1/search/users?q=x&has_bio=false"); len(screenNames(r, false)) != 10 || r.body["filtered_out"] != nil {
		t.Errorf("no filter: %s", r.text)
	}

	// Tweets are filtered by their author.
	onePage(t, fx, fakex.SearchJSON(fakex.TweetByUserEntryJSON("tweet-1", "100", prospect),
		fakex.TweetByUserEntryJSON("tweet-2", "101", bot), fakex.TweetReadCursorJSON("cursor-bottom-0", "NEXT")))
	r = get(t, base+"/v1/search/tweets?q=x&exclude_automated=true")
	if r.status != 200 || fmt.Sprint(screenNames(r, true)) != "[acme]" || r.body["filtered_out"] != float64(1) {
		t.Fatalf("tweets: %d %s", r.status, r.text)
	}
}

func TestServeFilterValidation(t *testing.T) {
	c, _ := fakex.NewClient(t)
	base := apiServer(t, c, "")
	for _, route := range []string{"/v1/search/users", "/v1/search/tweets"} {
		for _, bad := range []string{
			"min_followers=-1", "min_followers=lots", "max_followers=0", "min_followers=10&max_followers=5",
			"min_account_age_days=1.5", "min_follow_ratio=-0.1", "min_follow_ratio=NaN", "min_follow_ratio=Inf",
			"has_bio=maybe", "has_website=2", "has_email=yes", "exclude_default_avatar=x", "exclude_automated=x", "business_only=x",
		} {
			r := get(t, base+route+"?q=x&"+bad)
			if r.status != 400 || errorCode(r) != "bad_request" {
				t.Errorf("%s?%s: %d %s", route, bad, r.status, r.text)
			}
		}
	}
}

func TestServeFilteredPaging(t *testing.T) {
	c, fx := fakex.NewClient(t)
	base := apiServer(t, c, "")

	// Page 1 holds nothing that passes; page 2 does. One request reads
	// both instead of handing back an empty page.
	pages := map[string]string{
		"":   fakex.SearchJSON(fakex.UserEntryJSON("u1", bot), fakex.UserEntryJSON("u2", bot), fakex.TweetReadCursorJSON("cursor-bottom-1", "P2")),
		"P2": fakex.SearchJSON(fakex.UserEntryJSON("u3", prospect), fakex.TweetReadCursorJSON("cursor-bottom-2", "P3")),
		"P3": fakex.SearchJSON(),
	}
	fx.OnFunc("SearchTimeline", func(call fakex.Call) (int, string) {
		v := fakex.TweetReadVars(t, call)
		cur, _ := v["cursor"].(string)
		return 200, pages[cur]
	})
	r := get(t, base+"/v1/search/users?q=x&count=1&exclude_automated=true")
	if fmt.Sprint(screenNames(r, false)) != "[acme]" || r.body["filtered_out"] != float64(2) || r.body["next_cursor"] != "P3" {
		t.Fatalf("two pages: %s", r.text)
	}
	if n := fx.Count("SearchTimeline"); n != 2 {
		t.Fatalf("%d X pages read, want 2", n)
	}

	// The end of the results: no next_cursor, even with no items.
	r = get(t, base+"/v1/search/users?q=x&count=1&exclude_automated=true&cursor=P3")
	if items, _ := r.body["items"].([]any); r.status != 200 || len(items) != 0 || r.body["next_cursor"] != nil || r.body["filtered_out"] != float64(0) {
		t.Fatalf("end: %s", r.text)
	}

	// Nothing passes anywhere: the page budget bounds the request, and the
	// empty page still carries a cursor to go on from.
	before := fx.Count("SearchTimeline")
	n := 0
	fx.OnFunc("SearchTimeline", func(fakex.Call) (int, string) {
		n++
		return 200, fakex.SearchJSON(fakex.UserEntryJSON("u", bot), fakex.TweetReadCursorJSON("cursor-bottom", fmt.Sprintf("C%d", n)))
	})
	r = get(t, base+"/v1/search/users?q=x&exclude_automated=true")
	if items, _ := r.body["items"].([]any); len(items) != 0 || r.body["next_cursor"] != "C5" || r.body["filtered_out"] != float64(5) {
		t.Fatalf("budget: %s", r.text)
	}
	if got := fx.Count("SearchTimeline") - before; got != filterPageBudget {
		t.Fatalf("%d pages read, want %d", got, filterPageBudget)
	}

	// A failure on a later page returns what was collected so far.
	fx.OnFunc("SearchTimeline", func(call fakex.Call) (int, string) {
		if v := fakex.TweetReadVars(t, call); v["cursor"] == "P2" {
			return 500, `{}`
		}
		return 200, pages[""]
	})
	r = get(t, base+"/v1/search/users?q=x&exclude_automated=true")
	if items, _ := r.body["items"].([]any); r.status != 200 || len(items) != 0 || r.body["next_cursor"] != "P2" {
		t.Fatalf("partial: %d %s", r.status, r.text)
	}
}

// TestSpecDocumentsFilters keeps openapi.yaml in step with the filter
// parameters and the user fields.
func TestSpecDocumentsFilters(t *testing.T) {
	spec := string(openapiSpec)
	for _, name := range []string{"min_followers", "max_followers", "min_account_age_days", "min_follow_ratio", "has_bio",
		"has_website", "has_email", "exclude_default_avatar", "exclude_automated", "business_only", "filtered_out",
		"website:", "description_urls:", "emails:", "verified_type:", "business_account:", "is_business:",
		"default_profile_image:", "is_automated:", "protected:"} {
		if !strings.Contains(spec, name) {
			t.Errorf("%s is not documented", name)
		}
	}
}
