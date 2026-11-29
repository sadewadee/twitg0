package communities

import (
	"strings"

	"github.com/sadewadee/twitg0/tweets"
)

// blcTweetIDs joins the ids of tweets with commas.
func blcTweetIDs(ts []*tweets.Tweet) string {
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	return strings.Join(ids, ",")
}
