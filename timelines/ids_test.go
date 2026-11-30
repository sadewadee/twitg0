package timelines

import (
	"strings"

	"github.com/sadewadee/twitg0/tweets"
)

// tweetReadIDs joins the ids of tweets with commas; a nil entry reads "nil".
func tweetReadIDs(ts []*tweets.Tweet) string {
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = "nil"
		if t != nil {
			ids[i] = t.ID
		}
	}
	return strings.Join(ids, ",")
}
