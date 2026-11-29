package tweets

import (
	"context"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// X escapes &, < and > in tweet text; the text fields carry what the
// author typed, unescaped once, and Raw keeps X's form.
func TestTextIsUnescaped(t *testing.T) {
	c, fx := fakex.NewGuestClient(t)
	fx.On("guest/activate.json", `{"guest_token":"g"}`)
	if err := c.Activate(context.Background()); err != nil {
		t.Fatal(err)
	}
	quoted := `{"__typename":"Tweet","rest_id":"2","core":{"user_results":{"result":{"__typename":"User","rest_id":"8","core":{"screen_name":"q"}}}},` +
		`"legacy":{"full_text":"quoted &lt;b&gt; &amp; co"}}`
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":{"__typename":"Tweet","rest_id":"1",`+
		`"core":{"user_results":{"result":{"__typename":"User","rest_id":"7","core":{"screen_name":"a"}}}},`+
		`"legacy":{"full_text":"bakat &amp; keahlian, 1 &lt; 2 &gt; 0, literal &amp;amp;"},`+
		`"quoted_status_result":{"result":`+quoted+`}}}}}`)
	tw, err := GetByID(context.Background(), c, "1", "")
	if err != nil {
		t.Fatal(err)
	}
	const want = "bakat & keahlian, 1 < 2 > 0, literal &amp;"
	if tw.Text != want || tw.FullText != want {
		t.Fatalf("text %q / %q", tw.Text, tw.FullText)
	}
	if tw.Quote == nil || tw.Quote.FullText != "quoted <b> & co" {
		t.Fatalf("quote %+v", tw.Quote)
	}
	if raw := jsonx.Str(tw.Raw, "legacy", "full_text"); raw != "bakat &amp; keahlian, 1 &lt; 2 &gt; 0, literal &amp;amp;" {
		t.Fatalf("raw changed: %q", raw)
	}

	// A long post: the note-tweet body.
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":{"__typename":"Tweet","rest_id":"3",`+
		`"core":{"user_results":{"result":{"__typename":"User","rest_id":"7","core":{"screen_name":"a"}}}},`+
		`"legacy":{"full_text":"short &amp;"},`+
		`"note_tweet":{"note_tweet_results":{"result":{"text":"long &lt;tag&gt; &amp; more","entity_set":{}}}}}}}}`)
	if tw, err = GetByID(context.Background(), c, "3", ""); err != nil {
		t.Fatal(err)
	}
	if tw.FullText != "long <tag> & more" || tw.Text != "short &" {
		t.Fatalf("note tweet %q / %q", tw.FullText, tw.Text)
	}

	// A retweet takes the retweeted tweet's text, unescaped only once.
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":{"__typename":"Tweet","rest_id":"4",`+
		`"core":{"user_results":{"result":{"__typename":"User","rest_id":"7","core":{"screen_name":"a"}}}},`+
		`"legacy":{"full_text":"RT @q: x &amp;amp;","retweeted_status_result":{"result":`+
		`{"__typename":"Tweet","rest_id":"5","core":{"user_results":{"result":{"__typename":"User","rest_id":"8","core":{"screen_name":"q"}}}},`+
		`"legacy":{"full_text":"x &amp;amp; y"}}}}}}}}`)
	if tw, err = GetByID(context.Background(), c, "4", ""); err != nil {
		t.Fatal(err)
	}
	if tw.FullText != "x &amp; y" {
		t.Fatalf("retweet %q", tw.FullText)
	}
}
