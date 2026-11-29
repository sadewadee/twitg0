package tweets

import (
	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// TweetTombstone is what X shows in place of a tweet it no longer serves:
// deleted, withheld, or from an account that went private or was
// suspended. Text is X's notice ("This Post was deleted by the Post
// author...").
//
// The parsers skip tombstones - GetByID reports ErrTweetUnavailable and
// timelines leave the entry out - so callers meet this type only when they
// build one from Raw with ParseTombstone.
type TweetTombstone struct {
	ID   string
	Text string

	client *twitg0.Client
}

// ParseTombstone builds a TweetTombstone from the result X sends (the
// object with "__typename": "TweetTombstone") or from its inner
// "tombstone" object.
func ParseTombstone(c *twitg0.Client, tweetID string, data map[string]any) *TweetTombstone {
	text := jsonx.FirstNonEmpty(jsonx.Str(data, "tombstone", "text", "text"), jsonx.Str(data, "text", "text"))
	return &TweetTombstone{ID: tweetID, Text: text, client: c}
}

func (t *TweetTombstone) String() string { return `<TweetTombstone id="` + t.ID + `">` }
