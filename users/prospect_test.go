package users

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

func parseResult(t *testing.T, result string) *User {
	t.Helper()
	v, err := jsonx.Decode([]byte(result))
	if err != nil {
		t.Fatalf("%v: %s", err, result)
	}
	return Parse(nil, v.(map[string]any))
}

func TestWebsiteAndBioLinks(t *testing.T) {
	// Fetched through the client, as a lookup would.
	c, fx := fakex.NewClient(t)
	fx.On("UserByScreenName", `{"data":{"user":{"result":`+fakex.UserResultJSON("1", "acme",
		`"url":"https://t.co/abc","entities":{"url":{"urls":[{"url":"https://t.co/abc","expanded_url":"https://acme.example/"}]},`+
			`"description":{"urls":[{"url":"https://t.co/x","expanded_url":"https://shop.acme.example/"},{"url":"https://t.co/y"}]}}`, "")+`}}}`)
	u, err := GetByScreenName(context.Background(), c, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if u.URL != "https://t.co/abc" || u.Website() != "https://acme.example/" {
		t.Fatalf("url %q website %q", u.URL, u.Website())
	}
	if got := u.ExpandedDescriptionURLs(); !reflect.DeepEqual(got, []string{"https://shop.acme.example/", "https://t.co/y"}) {
		t.Fatalf("bio links %v", got)
	}

	// The newer profile_bio entities win; a link no entity expands is
	// kept as it is; no link at all is "".
	u = parseResult(t, fakex.UserResultJSON("2", "b", `"url":"https://t.co/old"`,
		`,"profile_bio":{"entities":{"url":{"urls":[{"expanded_url":"https://b.example"}]}}}`))
	if u.Website() != "https://b.example" {
		t.Fatalf("profile_bio website %q", u.Website())
	}
	if u := parseResult(t, fakex.UserResultJSON("3", "c", `"url":"https://c.example"`, "")); u.Website() != "https://c.example" {
		t.Fatalf("plain url %q", u.Website())
	}
	if u := parseResult(t, fakex.UserResultJSON("4", "d", "", "")); u.Website() != "" || len(u.ExpandedDescriptionURLs()) != 0 {
		t.Fatalf("no link: %q %v", u.Website(), u.ExpandedDescriptionURLs())
	}
}

func TestExtractEmails(t *testing.T) {
	for text, want := range map[string][]string{
		"Contact: Sales@Acme.Example or support@acme.example.":    {"sales@acme.example", "support@acme.example"},
		"dupe a@b.co and A@B.CO":                                  {"a@b.co"},
		"jane.doe+x@mail.example.co.uk":                           {"jane.doe+x@mail.example.co.uk"},
		"hello [at] example [dot] com":                            {"hello@example.com"},
		"hello(at)example(dot)co(dot)id":                          {"hello@example.co.id"},
		"biz {AT} shop <dot> io":                                  {"biz@shop.io"},
		"mixed@example[dot]org":                                   {"mixed@example.org"},
		"ping @golang and @x.com or @john_doe":                    nil,
		"meet me at the cafe dot com":                             nil,
		"see x.com/@handle.dev":                                   nil,
		"email:@john.com":                                         nil,
		"not an address: a@b":                                     nil,
		"trailing a@b.c":                                          nil,
		"no tld glue a@b.comX1":                                   nil,
		"":                                                        nil,
		"✉ info@acme.example — DMs open":                          {"info@acme.example"},
		"two@a.example,three@b.example":                           {"two@a.example", "three@b.example"},
		"hi (at) there":                                           nil,
		"x [at] y [dot] z":                                        nil, // a one-letter TLD is not one
		"follow @acme [at] events":                                nil,
		"write to\nteam@acme.example":                             {"team@acme.example"},
		"https://acme.example/contact?to=sales@acme.example":      {"sales@acme.example"},
		"(contact: hi@acme.example)":                              {"hi@acme.example"},
		"<hi@acme.example>":                                       {"hi@acme.example"},
		"\"hi@acme.example\"":                                     {"hi@acme.example"},
		"hi@acme-shop.example":                                    {"hi@acme-shop.example"},
		"hi@-acme.example":                                        nil,
		"name [at] domain [dot] com, other [at] domain [dot] com": {"name@domain.com", "other@domain.com"},
		"UPPER [AT] CASE [DOT] COM":                               {"upper@case.com"},
		"aé@acme.example ok@acme.example":                         {"ok@acme.example"},
		"x@y.example.":                                            {"x@y.example"},
	} {
		got := ExtractEmails(text)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ExtractEmails(%q) = %v, want %v", text, got, want)
		}
	}
	u := parseResult(t, fakex.UserResultJSON("1", "a", `"description":"Founder. hello [at] acme [dot] io"`, ""))
	if got := u.Emails(); !reflect.DeepEqual(got, []string{"hello@acme.io"}) {
		t.Fatalf("Emails = %v", got)
	}
}

func TestAccountKind(t *testing.T) {
	personal := parseResult(t, fakex.UserResultJSON("1", "jack", "", `,"business_account":{},"professional":null,"affiliates_highlighted_label":{"label":{"userLabelType":"BusinessLabel"}}`))
	if personal.IsBusiness() || personal.BusinessAccount() != nil {
		t.Fatal("an affiliated person is not a business")
	}
	for name, result := range map[string]string{
		"gold check":   fakex.UserResultJSON("2", "a", `"verified_type":"Business"`, ""),
		"affiliates":   fakex.UserResultJSON("3", "b", "", `,"business_account":{"affiliates_count":40}`),
		"professional": fakex.UserResultJSON("4", "c", "", `,"professional":{"professional_type":"Business","category":[]}`),
	} {
		if u := parseResult(t, result); !u.IsBusiness() {
			t.Errorf("%s: not a business", name)
		}
	}
	creator := parseResult(t, fakex.UserResultJSON("5", "d", "", `,"professional":{"professional_type":"Creator"}`))
	if creator.IsBusiness() || creator.ProfessionalType() != "Creator" {
		t.Fatal("a creator is not a business")
	}
}

func TestAvatarAgeRatio(t *testing.T) {
	u := parseResult(t, fakex.UserResultJSON("1", "a", `"default_profile_image":true`, ""))
	if !u.HasDefaultAvatar() {
		t.Fatal("legacy flag")
	}
	u = parseResult(t, fakex.UserResultJSON("1", "a", "", `,"avatar":{"image_url":"https://abs.twimg.com/sticky/default_profile_images/default_profile_normal.png"}`))
	if !u.HasDefaultAvatar() {
		t.Fatal("default image URL")
	}

	u = parseResult(t, fakex.UserResultJSON("1", "a", `"created_at":"Mon Jan 01 00:00:00 +0000 2024","followers_count":10,"friends_count":4`, ""))
	now := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	if u.AccountAge(now) != 30*24*time.Hour || u.AccountAge(now.AddDate(-1, 0, 0)) != 0 {
		t.Fatalf("age %v", u.AccountAge(now))
	}
	if u.FollowRatio() != 2.5 {
		t.Fatalf("ratio %v", u.FollowRatio())
	}
	if (&User{FollowersCount: 3}).FollowRatio() != math.Inf(1) || (&User{}).FollowRatio() != 0 {
		t.Fatal("ratio with no following")
	}
	if (&User{}).AccountAge(now) != 0 {
		t.Fatal("unknown age")
	}
}

func TestFilter(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	good := parseResult(t, fakex.UserResultJSON("1", "good",
		`"created_at":"Mon Jan 01 00:00:00 +0000 2024","followers_count":500,"friends_count":100,"description":"Shop. sales@good.example",`+
			`"url":"https://t.co/g","entities":{"url":{"urls":[{"expanded_url":"https://good.example"}]}},"verified_type":"Business"`, ""))
	all := Filter{MinFollowers: 100, MaxFollowers: 1000, MinAccountAge: 30 * 24 * time.Hour, MinFollowRatio: 2,
		HasBio: true, HasWebsite: true, HasEmail: true, ExcludeDefaultAvatar: true, ExcludeAutomated: true, BusinessOnly: true,
		Now: func() time.Time { return now }}
	if !all.Match(good) {
		t.Fatal("the good account must pass every condition")
	}
	if !(Filter{}).Match(good) || !(Filter{}).IsZero() || all.IsZero() {
		t.Fatal("zero filter")
	}
	if (Filter{HasBio: true}).Match(nil) || !(Filter{}).Match(nil) {
		t.Fatal("nil user")
	}

	// Each condition on its own drops an account that fails only it.
	fails := map[string]struct {
		f      Filter
		mutate func(u *User)
	}{
		"min_followers":          {Filter{MinFollowers: 501}, nil},
		"max_followers":          {Filter{MaxFollowers: 499}, nil},
		"min_account_age":        {Filter{MinAccountAge: 200 * 24 * time.Hour, Now: func() time.Time { return now }}, nil},
		"unknown age":            {Filter{MinAccountAge: time.Hour}, func(u *User) { u.CreatedAt = "" }},
		"min_follow_ratio":       {Filter{MinFollowRatio: 5.01}, nil},
		"has_bio":                {Filter{HasBio: true}, func(u *User) { u.Description = "  " }},
		"has_website":            {Filter{HasWebsite: true}, func(u *User) { u.URL, u.URLs = "", nil }},
		"has_email":              {Filter{HasEmail: true}, func(u *User) { u.Description = "ping @sales" }},
		"exclude_default_avatar": {Filter{ExcludeDefaultAvatar: true}, func(u *User) { u.DefaultProfileImage = true }},
		"exclude_automated":      {Filter{ExcludeAutomated: true}, func(u *User) { u.IsAutomated = true }},
		"business_only":          {Filter{BusinessOnly: true}, func(u *User) { u.VerifiedType = "" }},
	}
	for name, tc := range fails {
		u := *good
		if tc.mutate != nil {
			tc.mutate(&u)
		}
		if tc.f.Match(&u) {
			t.Errorf("%s: kept an account that fails it", name)
		}
		if tc.mutate != nil && !tc.f.Match(good) {
			t.Errorf("%s: dropped the good account", name)
		}
	}
}
