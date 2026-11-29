package tweets

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const createdTweetResult = `{"result":{"__typename":"Tweet","rest_id":"100",
 "core":{"user_results":{"result":{"__typename":"User","rest_id":"42","core":{"name":"Gopher","screen_name":"gopher"}}}},
 "legacy":{"full_text":"hello","in_reply_to_status_id_str":"7"}}}`

// gqlBody decodes the JSON body of the last request matching match.
func gqlBody(t *testing.T, fx *fakex.X, match string) any {
	t.Helper()
	body, err := jsonx.Decode([]byte(fx.Last(match).Body))
	if err != nil {
		t.Fatalf("%s: body is not JSON: %v", match, err)
	}
	return body
}

// formBody decodes the urlencoded body of the last request matching match.
func formBody(t *testing.T, fx *fakex.X, match string) url.Values {
	t.Helper()
	call := fx.Last(match)
	if ct := call.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
		t.Errorf("%s: content type = %q", match, ct)
	}
	form, err := url.ParseQuery(call.Body)
	if err != nil {
		t.Fatal(err)
	}
	return form
}

func TestCreateTweetPlain(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/CreateTweet", `{"data":{"create_tweet":{"tweet_results":`+createdTweetResult+`}}}`)
	tw, err := Create(context.Background(), c, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if tw.ID != "100" || tw.Text != "hello" || tw.User == nil || tw.User.ScreenName != "gopher" {
		t.Fatalf("bad tweet: %+v", tw)
	}
	call := fx.Last("/CreateTweet")
	if call.Method != "POST" {
		t.Errorf("method = %s", call.Method)
	}
	body := gqlBody(t, fx, "/CreateTweet")
	if jsonx.Str(body, "queryId") != "wUgPBh9hEKhMMGlg8uDuFw" || !jsonx.Has(body, "features", "responsive_web_edit_tweet_api_enabled") {
		t.Errorf("queryId / features missing: %s", call.Body)
	}
	// Empty lists must be sent as [], not null.
	if want := `{"dark_request":false,"media":{"media_entities":[],"possibly_sensitive":false},"semantic_annotation_ids":[],"tweet_text":"hello"}`; core.MustJSON(jsonx.Map(body, "variables")) != want {
		t.Errorf("variables = %s\nwant        %s", core.MustJSON(jsonx.Map(body, "variables")), want)
	}
}

func TestCreateTweetOptions(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/CreateTweet", `{"data":{"create_tweet":{"tweet_results":`+createdTweetResult+`}}}`)
	_, err := Create(context.Background(), c, "hi", &CreateTweetOptions{
		MediaIDs:            []string{"11", "12"},
		PollURI:             "card://1",
		ReplyTo:             "7",
		ConversationControl: "Mentioned", // case-insensitive like upstream
		AttachmentURL:       "https://x.com/a/status/1",
		CommunityID:         "555",
		ShareWithFollowers:  true,
		EditTweetID:         "99",
	})
	if err != nil {
		t.Fatal(err)
	}
	v := jsonx.Map(gqlBody(t, fx, "/CreateTweet"), "variables")
	want := `{"attachment_url":"https://x.com/a/status/1","broadcast":true,"card_uri":"card://1",` +
		`"conversation_control":{"mode":"ByInvitation"},"dark_request":false,"edit_options":{"previous_tweet_id":"99"},` +
		`"media":{"media_entities":[{"media_id":"11","tagged_users":[]},{"media_id":"12","tagged_users":[]}],"possibly_sensitive":false},` +
		`"reply":{"exclude_reply_user_ids":[],"in_reply_to_tweet_id":"7"},` +
		`"semantic_annotation_ids":[{"domain_id":"31","entity_id":"555","group_id":"8"}],"tweet_text":"hi"}`
	if got := core.MustJSON(v); got != want {
		t.Errorf("variables = %s\nwant        %s", got, want)
	}

	for control, mode := range map[ConversationControl]string{ConversationFollowers: "Community", ConversationVerified: "Verified"} {
		if _, err := Create(context.Background(), c, "hi", &CreateTweetOptions{ConversationControl: control}); err != nil {
			t.Fatal(err)
		}
		if got := jsonx.Str(gqlBody(t, fx, "/CreateTweet"), "variables", "conversation_control", "mode"); got != mode {
			t.Errorf("%s -> mode %q, want %q", control, got, mode)
		}
	}

	before := fx.Count("/CreateTweet")
	_, err = Create(context.Background(), c, "hi", &CreateTweetOptions{ConversationControl: "nobody"})
	var apiErr *twitg0.APIError
	if err == nil || errors.As(err, &apiErr) || fx.Count("/CreateTweet") != before {
		t.Fatalf("want an argument error and no request, got %v", err)
	}
}

func TestCreateNoteTweet(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("/CreateNoteTweet", `{"data":{"notetweet_create":{"tweet_results":`+createdTweetResult+`}}}`)
	ctx := context.Background()

	tw, err := Create(ctx, c, "long", &CreateTweetOptions{IsNoteTweet: true})
	if err != nil || tw.ID != "100" {
		t.Fatal(tw, err)
	}
	body := gqlBody(t, fx, "/CreateNoteTweet")
	if jsonx.Str(body, "queryId") != "WCcsCWTsiPteFwUxjI6OmA" || core.MustJSON(jsonx.Map(body, "features")) != core.MustJSON(api.NoteTweetFeatures) {
		t.Errorf("note tweet did not use its own query id / features")
	}
	if jsonx.Has(body, "variables", "richtext_options") {
		t.Errorf("richtext_options sent without being set")
	}

	// Rich text implies a note tweet, and the result is read from the note
	// tweet shape even though IsNoteTweet was left false.
	tags := []map[string]any{{"from_index": 0, "to_index": 4, "richtext_types": []string{"Bold"}}}
	tw, err = Create(ctx, c, "long", &CreateTweetOptions{RichtextOptions: tags})
	if err != nil || tw.ID != "100" {
		t.Fatal(tw, err)
	}
	got := core.MustJSON(jsonx.Dig(gqlBody(t, fx, "/CreateNoteTweet"), "variables", "richtext_options"))
	if want := `{"richtext_tags":[{"from_index":0,"richtext_types":["Bold"],"to_index":4}]}`; got != want {
		t.Errorf("richtext_options = %s", got)
	}
	if n := fx.Count("/CreateTweet"); n != 0 {
		t.Errorf("%d requests went to CreateTweet", n)
	}

	// As with twifork's `is not None`, an empty list of tags still makes a
	// note tweet; only nil leaves the option out.
	before := fx.Count("/CreateNoteTweet")
	if _, err = Create(ctx, c, "long", &CreateTweetOptions{RichtextOptions: []map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if got := core.MustJSON(jsonx.Dig(gqlBody(t, fx, "/CreateNoteTweet"), "variables", "richtext_options")); got != `{"richtext_tags":[]}` || fx.Count("/CreateNoteTweet") != before+1 {
		t.Errorf("empty richtext_options = %s", got)
	}
}

func TestCreateTweetErrors(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.On("/CreateTweet", `{"errors":[{"message":"Authorization: Status is a duplicate. (187)","code":187}],"data":{}}`)
	_, err := Create(ctx, c, "x", nil)
	if !errors.Is(err, twitg0.ErrDuplicateTweet) || !errors.Is(err, twitg0.ErrCouldNotTweet) {
		t.Fatalf("want ErrDuplicateTweet, got %v", err)
	}

	// The code may sit under extensions; the message leads the error.
	fx.On("/CreateTweet", `{"errors":[{"message":"You've hit the daily limit. (501)","extensions":{"code":501},"path":["create_tweet"]}],"data":{}}`)
	_, err = Create(ctx, c, "x", nil)
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || apiErr.Kind != twitg0.ErrCouldNotTweet || apiErr.Code != 501 || apiErr.Message != "You've hit the daily limit. (501)" {
		t.Fatalf("want ErrCouldNotTweet code 501, got %v", err)
	}

	// A refusal that leaves only a shell of data is still a refusal.
	fx.On("/CreateTweet", `{"errors":[{"message":"nope"}],"data":{"create_tweet":{}}}`)
	if _, err = Create(ctx, c, "x", nil); !errors.Is(err, twitg0.ErrCouldNotTweet) {
		t.Fatalf("want ErrCouldNotTweet, got %v", err)
	}

	// A nested field failing next to a usable tweet is not a failure.
	fx.On("/CreateTweet", `{"errors":[{"message":"card decode","path":["create_tweet","tweet_results","result","card"]}],
	 "data":{"create_tweet":{"tweet_results":`+createdTweetResult+`}}}`)
	if tw, err := Create(ctx, c, "x", nil); err != nil || tw.ID != "100" {
		t.Fatal(tw, err)
	}

	// X sometimes answers 200 with tweet results that hold no readable
	// tweet. The post went through, so that is no error: twifork returns
	// None there, and so does this.
	for _, results := range []string{`{}`, `null`, `{"result":{"__typename":"TweetTombstone"}}`, `{"result":{"rest_id":"100","legacy":{}}}`} {
		fx.On("/CreateTweet", `{"data":{"create_tweet":{"tweet_results":`+results+`}}}`)
		if tw, err := Create(ctx, c, "x", nil); tw != nil || err != nil {
			t.Fatalf("tweet_results %s: want nil, nil, got %v, %v", results, tw, err)
		}
	}

	// No tweet_results at all is where twifork dies on a KeyError.
	for _, body := range []string{`{"data":{"create_tweet":{}}}`, `{"data":{}}`, `{}`} {
		fx.On("/CreateTweet", body)
		if tw, err := Create(ctx, c, "x", nil); tw != nil || !errors.Is(err, twitg0.ErrCouldNotTweet) {
			t.Fatalf("%s: want ErrCouldNotTweet and no tweet, got %v, %v", body, tw, err)
		}
	}
}

func TestCreateScheduledTweet(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	at := time.Unix(1900000000, 0)

	fx.On("/CreateScheduledTweet", `{"data":{"tweet":{"rest_id":"321"}}}`)
	id, err := CreateScheduled(ctx, c, at, "later", []string{"11"})
	if err != nil || id != "321" {
		t.Fatal(id, err)
	}
	body := gqlBody(t, fx, "/CreateScheduledTweet")
	want := `{"execute_at":1900000000,"post_tweet_request":{"auto_populate_reply_metadata":false,"exclude_reply_user_ids":[],"media_ids":["11"],"status":"later"}}`
	if got := core.MustJSON(jsonx.Map(body, "variables")); got != want {
		t.Errorf("variables = %s\nwant        %s", got, want)
	}
	if jsonx.Has(body, "features") || jsonx.Str(body, "queryId") != "LCVzRQGxOaGnOnYH01NQXg" {
		t.Errorf("unexpected body: %s", fx.Last("/CreateScheduledTweet").Body)
	}

	if _, err = CreateScheduled(ctx, c, at, "later", nil); err != nil {
		t.Fatal(err)
	}
	// No media is sent as null, the way twifork sends its None.
	if got := fx.Last("/CreateScheduledTweet").Body; !strings.Contains(got, `"media_ids":null`) {
		t.Errorf("media_ids must be null: %s", got)
	}

	fx.On("/CreateScheduledTweet", `{"errors":[{"message":"too soon","code":999}],"data":{}}`)
	if _, err = CreateScheduled(ctx, c, at, "later", nil); !errors.Is(err, twitg0.ErrCouldNotTweet) || !strings.Contains(err.Error(), "too soon") {
		t.Fatalf("want ErrCouldNotTweet, got %v", err)
	}
	fx.On("/CreateScheduledTweet", `{"data":{"tweet":{}}}`)
	if _, err = CreateScheduled(ctx, c, at, "later", nil); !errors.Is(err, twitg0.ErrCouldNotTweet) {
		t.Fatalf("want ErrCouldNotTweet for a missing id, got %v", err)
	}
}

func TestScheduledTweets(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/FetchScheduledTweets", `{"data":{"viewer":{"scheduled_tweet_list":[
	 {"rest_id":"321","scheduling_info":{"execute_at":1900000000,"state":"Scheduled"},
	  "tweet_create_request":{"type":"PostTweetRequest","status":"later","media_ids":["11"]},
	  "media_entities":[{"media_info":{"__typename":"ApiImage","original_img_url":"https://pbs.twimg.com/a.jpg"}},{"broken":true}]},
	 {"rest_id":"322","scheduling_info":{"execute_at":1900000000000}},
	 "junk"]}}}`)
	list, err := GetScheduled(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("%d scheduled tweets, want 2", len(list))
	}
	st := list[0]
	if st.ID != "321" || st.ExecuteAt != 1900000000 || st.State != "Scheduled" || st.Type != "PostTweetRequest" || st.Text != "later" {
		t.Fatalf("bad scheduled tweet: %+v", st)
	}
	if len(st.Media) != 1 || jsonx.Str(st.Media[0], "original_img_url") != "https://pbs.twimg.com/a.jpg" {
		t.Errorf("media = %v", st.Media)
	}
	// Seconds and milliseconds read as the same instant.
	if !st.ExecuteAtTime().Equal(time.Unix(1900000000, 0)) || !list[1].ExecuteAtTime().Equal(time.Unix(1900000000, 0)) {
		t.Errorf("ExecuteAtTime = %v / %v", st.ExecuteAtTime(), list[1].ExecuteAtTime())
	}
	if !(&ScheduledTweet{}).ExecuteAtTime().IsZero() {
		t.Error("a missing ExecuteAt must read as the zero time")
	}
	call := fx.Last("/FetchScheduledTweets")
	if call.Method != "GET" || call.Query["variables"] != `{"ascending":true}` {
		t.Errorf("%s variables = %s", call.Method, call.Query["variables"])
	}

	fx.On("/DeleteScheduledTweet", `{"data":{"scheduledtweet_delete":"Done"}}`)
	if err := st.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if got := core.MustJSON(jsonx.Map(gqlBody(t, fx, "/DeleteScheduledTweet"), "variables")); got != `{"scheduled_tweet_id":"321"}` {
		t.Errorf("variables = %s", got)
	}

	fx.On("/FetchScheduledTweets", `{"data":{"viewer":{}}}`)
	if list, err = GetScheduled(ctx, c); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestTweetMutations(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	cases := []struct {
		name     string
		do       func(context.Context, *twitg0.Client, string) error
		endpoint string
		response string
		want     string // variables
	}{
		{"DeleteTweet", Delete, api.GQLDeleteTweet, `{"data":{"delete_tweet":{"tweet_results":{}}}}`, `{"dark_request":false,"tweet_id":"5"}`},
		{"DeleteScheduledTweet", DeleteScheduled, api.GQLDeleteScheduledTweet, `{"data":{"scheduledtweet_delete":"Done"}}`, `{"scheduled_tweet_id":"5"}`},
		{"FavoriteTweet", Favorite, api.GQLFavoriteTweet, `{"data":{"favorite_tweet":"Done"}}`, `{"tweet_id":"5"}`},
		{"UnfavoriteTweet", Unfavorite, api.GQLUnfavoriteTweet, `{"data":{"unfavorite_tweet":"Done"}}`, `{"tweet_id":"5"}`},
		{"Retweet", Retweet, api.GQLCreateRetweet, `{"data":{"create_retweet":{"retweet_results":{"result":{"rest_id":"6"}}}}}`, `{"dark_request":false,"tweet_id":"5"}`},
		{"DeleteRetweet", DeleteRetweet, api.GQLDeleteRetweet, `{"data":{"unretweet":{"source_tweet_results":{"result":{"rest_id":"5"}}}}}`, `{"dark_request":false,"source_tweet_id":"5"}`},
	}
	for _, tc := range cases {
		match := "POST " + tc.endpoint
		fx.On(match, tc.response)
		if err := tc.do(ctx, c, "5"); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		body := gqlBody(t, fx, match)
		parts := strings.Split(tc.endpoint, "/")
		if got := core.MustJSON(jsonx.Map(body, "variables")); got != tc.want {
			t.Errorf("%s: variables = %s, want %s", tc.name, got, tc.want)
		}
		if jsonx.Str(body, "queryId") != parts[len(parts)-2] || jsonx.Has(body, "features") {
			t.Errorf("%s: unexpected body %s", tc.name, fx.Last(match).Body)
		}

		// A 200 is a success whatever the body says: X also answers 200
		// with an errors array when the mutation changed nothing ("already
		// liked"), and twifork hands that response back without raising.
		fx.On(match, `{"errors":[{"message":"already done","code":139}],"data":{}}`)
		if err := tc.do(ctx, c, "5"); err != nil {
			t.Errorf("%s: a 200 with body errors must not fail, got %v", tc.name, err)
		}
		// An HTTP error still is one.
		fx.OnStatus(match, 403, `{"errors":[{"message":"nope","code":200}]}`)
		if err := tc.do(ctx, c, "5"); !errors.Is(err, twitg0.ErrForbidden) {
			t.Errorf("%s: want ErrForbidden, got %v", tc.name, err)
		}
	}
}

func TestPinTweet(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("account/pin_tweet.json", `{"pinned_tweets":["5"]}`)
	fx.On("account/unpin_tweet.json", `{"pinned_tweets":[]}`)

	if err := Pin(ctx, c, "5"); err != nil {
		t.Fatal(err)
	}
	if form := formBody(t, fx, "POST "+api.V11PinTweet); form.Encode() != "id=5" {
		t.Errorf("pin form = %s", form.Encode())
	}
	if err := Unpin(ctx, c, "5"); err != nil {
		t.Fatal(err)
	}
	if form := formBody(t, fx, "POST "+api.V11UnpinTweet); form.Encode() != "id=5" {
		t.Errorf("unpin form = %s", form.Encode())
	}

	fx.OnStatus("account/pin_tweet.json", 404, `{"errors":[{"code":144,"message":"No status found with that ID."}]}`)
	if err := Pin(ctx, c, "5"); !errors.Is(err, twitg0.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestCreatePoll(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("cards/create.json", `{"card_uri":"card://123","status":"OK"}`)

	uri, err := CreatePoll(ctx, c, []string{"Go", "Python", "Both & more"}, 60)
	if err != nil || uri != "card://123" {
		t.Fatal(uri, err)
	}
	form := formBody(t, fx, "POST "+api.V11CreateCard)
	// card_data is a JSON document inside a form field.
	card, err := jsonx.Decode([]byte(form.Get("card_data")))
	if err != nil || len(form) != 1 {
		t.Fatalf("card_data = %q (%v)", form.Get("card_data"), err)
	}
	want := map[string]string{
		"twitter:card":                  "poll3choice_text_only",
		"twitter:api:api:endpoint":      "1",
		"twitter:long:duration_minutes": "60",
		"twitter:string:choice1_label":  "Go",
		"twitter:string:choice2_label":  "Python",
		"twitter:string:choice3_label":  "Both & more",
	}
	if len(jsonx.Map(card)) != len(want) {
		t.Errorf("card_data = %s", form.Get("card_data"))
	}
	for k, v := range want {
		if got := jsonx.Str(card, k); got != v {
			t.Errorf("card_data[%s] = %q, want %q", k, got, v)
		}
	}
	// The duration is a JSON number, the endpoint a string.
	if !strings.Contains(form.Get("card_data"), `"twitter:long:duration_minutes":60,`) || !strings.Contains(form.Get("card_data"), `"twitter:api:api:endpoint":"1"`) {
		t.Errorf("card_data types: %s", form.Get("card_data"))
	}

	// The number of choices is X's to judge: any is sent, as twifork does.
	for _, choices := range [][]string{nil, {"only"}, {"1", "2", "3", "4", "5"}} {
		if _, err := CreatePoll(ctx, c, choices, 60); err != nil {
			t.Errorf("%d choices: %v", len(choices), err)
		}
		card, _ := jsonx.Decode([]byte(formBody(t, fx, "cards/create.json").Get("card_data")))
		if want := "poll" + strconv.Itoa(len(choices)) + "choice_text_only"; jsonx.Str(card, "twitter:card") != want || len(jsonx.Map(card)) != 3+len(choices) {
			t.Errorf("%d choices: card_data = %v", len(choices), card)
		}
	}
	fx.OnStatus("cards/create.json", 400, `{"errors":[{"message":"bad card"}]}`)
	if _, err = CreatePoll(ctx, c, []string{"only"}, 60); !errors.Is(err, twitg0.ErrBadRequest) {
		t.Fatalf("want X's refusal, got %v", err)
	}

	fx.On("cards/create.json", `{}`)
	if _, err = CreatePoll(ctx, c, []string{"a", "b"}, 60); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter for a missing card uri, got %v", err)
	}
}

const votedCard = `{"card":{"name":"poll2choice_text_only","url":"card://123","binding_values":{
 "choice1_label":{"type":"STRING","string_value":"Go"},"choice1_count":{"type":"STRING","string_value":"8"},
 "choice2_label":{"type":"STRING","string_value":"Python"},"choice2_count":{"type":"STRING","string_value":"3"},
 "selected_choice":{"type":"STRING","string_value":"1"},"duration_minutes":{"type":"STRING","string_value":"60"},
 "counts_are_final":{"type":"BOOLEAN","boolean_value":false}}}}`

func TestVote(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("capi/passthrough/1", votedCard)

	poll, err := Vote(ctx, c, "1", "card://123", "100", "poll2choice_text_only")
	if err != nil {
		t.Fatal(err)
	}
	if poll.ID != "card://123" || poll.Name != "poll2choice_text_only" || poll.SelectedChoice != "1" || poll.DurationMinutes != 60 || poll.Tweet != nil {
		t.Fatalf("bad poll: %+v", poll)
	}
	if len(poll.Choices) != 2 || poll.Choices[0] != (PollChoice{Number: "1", Label: "Go", Count: 8}) || poll.Choices[1].Count != 3 {
		t.Fatalf("bad choices: %+v", poll.Choices)
	}
	want := url.Values{
		"twitter:string:card_uri":           {"card://123"},
		"twitter:long:original_tweet_id":    {"100"},
		"twitter:string:response_card_name": {"poll2choice_text_only"},
		"twitter:string:cards_platform":     {"Web-12"},
		"twitter:string:selected_choice":    {"1"},
	}
	if form := formBody(t, fx, "POST "+api.V11Vote); form.Encode() != want.Encode() {
		t.Errorf("form = %s\nwant   %s", form.Encode(), want.Encode())
	}

	fx.On("capi/passthrough/1", `{}`)
	if _, err = Vote(ctx, c, "1", "card://123", "100", "poll2choice_text_only"); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter for a missing card, got %v", err)
	}
}

func TestPollVote(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("capi/passthrough/1", votedCard)

	tweet := &Tweet{ID: "100"}
	poll := &Poll{
		client: c, Tweet: tweet, ID: "card://123", Name: "poll2choice_text_only",
		Choices: []PollChoice{{Number: "1", Label: "Go"}, {Number: "2", Label: "Python"}},
	}
	// A label is translated to the number X wants.
	updated, err := poll.Vote(ctx, "Python")
	if err != nil {
		t.Fatal(err)
	}
	form := formBody(t, fx, "capi/passthrough/1")
	if form.Get("twitter:string:selected_choice") != "2" || form.Get("twitter:long:original_tweet_id") != "100" ||
		form.Get("twitter:string:card_uri") != "card://123" || form.Get("twitter:string:response_card_name") != "poll2choice_text_only" {
		t.Errorf("form = %s", form.Encode())
	}
	// The updated poll is built from the vote response alone, as in
	// twifork: it has no tweet, so voting again goes through the original.
	if updated.Tweet != nil || updated.SelectedChoice != "1" {
		t.Errorf("updated poll: %+v", updated)
	}
	if _, err = updated.Vote(ctx, "1"); err == nil {
		t.Error("a poll without a tweet voted")
	}
	if _, err = poll.Vote(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if got := formBody(t, fx, "capi/passthrough/1").Get("twitter:string:selected_choice"); got != "1" {
		t.Errorf("a number must pass through, got %q", got)
	}

	before := fx.Count("capi/passthrough/1")
	if _, err = (&Poll{client: c}).Vote(ctx, "1"); err == nil {
		t.Error("a poll without a tweet voted")
	}
	if _, err = (&Poll{Tweet: tweet}).Vote(ctx, "1"); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
	if fx.Count("capi/passthrough/1") != before {
		t.Error("request sent by an unusable poll")
	}
}

func TestTweetWriteMethods(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	tweet := &Tweet{client: c, ID: "5"}
	cases := []struct {
		name string
		do   func(context.Context) error
		// match selects the request, key the variable holding the id.
		match, key string
	}{
		{"Delete", tweet.Delete, "/DeleteTweet", "tweet_id"},
		{"Favorite", tweet.Favorite, "/FavoriteTweet", "tweet_id"},
		{"Unfavorite", tweet.Unfavorite, "/UnfavoriteTweet", "tweet_id"},
		{"Retweet", tweet.Retweet, "/CreateRetweet", "tweet_id"},
		{"DeleteRetweet", tweet.DeleteRetweet, "/DeleteRetweet", "source_tweet_id"},
	}
	for _, tc := range cases {
		fx.On(tc.match, `{"data":{"ok":"Done"}}`)
		if err := tc.do(ctx); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := jsonx.Str(gqlBody(t, fx, tc.match), "variables", tc.key); got != "5" {
			t.Errorf("%s: %s = %q", tc.name, tc.key, got)
		}
	}

	fx.On("account/pin_tweet.json", `{}`)
	fx.On("account/unpin_tweet.json", `{}`)
	if err := tweet.Pin(ctx); err != nil || formBody(t, fx, "account/pin_tweet.json").Get("id") != "5" {
		t.Errorf("Pin: %v", err)
	}
	if err := tweet.Unpin(ctx); err != nil || formBody(t, fx, "account/unpin_tweet.json").Get("id") != "5" {
		t.Errorf("Unpin: %v", err)
	}

	// As in twifork, the tweet's own id is sent, even for a retweet.
	retweet := &Tweet{client: c, ID: "6", RetweetedTweet: &Tweet{ID: "5"}}
	if err := retweet.DeleteRetweet(ctx); err != nil {
		t.Fatal(err)
	}
	if got := jsonx.Str(gqlBody(t, fx, "/DeleteRetweet"), "variables", "source_tweet_id"); got != "6" {
		t.Errorf("DeleteRetweet used %q, want the tweet's own id", got)
	}

	// Reply sets ReplyTo without touching the caller's options.
	fx.On("/CreateTweet", `{"data":{"create_tweet":{"tweet_results":`+createdTweetResult+`}}}`)
	opts := &CreateTweetOptions{MediaIDs: []string{"11"}, ReplyTo: "other"}
	reply, err := tweet.Reply(ctx, "hello", opts)
	if err != nil || reply.InReplyTo != "7" {
		t.Fatal(reply, err)
	}
	v := jsonx.Map(gqlBody(t, fx, "/CreateTweet"), "variables")
	if jsonx.Str(v, "reply", "in_reply_to_tweet_id") != "5" || jsonx.Str(v, "media", "media_entities", 0, "media_id") != "11" || opts.ReplyTo != "other" {
		t.Errorf("reply variables = %s, opts = %+v", core.MustJSON(v), opts)
	}
	if _, err = tweet.Reply(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}

	detached := &Tweet{ID: "5"}
	if err := detached.Delete(ctx); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
	if _, err := detached.Reply(ctx, "x", nil); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
	if err := (&ScheduledTweet{ID: "1"}).Delete(ctx); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
}
