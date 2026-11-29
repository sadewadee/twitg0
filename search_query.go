package twitg0

import (
	"context"
	"fmt"
	"strings"
)

// SearchFilter is a value of the `filter:` search operator.
type SearchFilter string

const (
	SearchFilterMedia       SearchFilter = "media"
	SearchFilterRetweets    SearchFilter = "retweets"
	SearchFilterNativeVideo SearchFilter = "native_video"
	SearchFilterPeriscope   SearchFilter = "periscope"
	SearchFilterVine        SearchFilter = "vine"
	SearchFilterImages      SearchFilter = "images"
	SearchFilterTwimg       SearchFilter = "twimg"
	SearchFilterLinks       SearchFilter = "links"
)

// SearchOptions are the search operators BuildQuery appends to a query. The
// zero value (or nil) adds nothing.
type SearchOptions struct {
	ExactPhrases    []string // each must appear verbatim
	OrKeywords      []string // at least one must appear
	ExcludeKeywords []string // none may appear
	Hashtags        []string // without the #
	FromUser        string   // only tweets by this screen name
	ToUser          string   // only tweets sent to this screen name
	// Place restricts the search to a place, e.g. "Warsaw". X has retired
	// the near:, within: and geocode: operators - they return nothing - so
	// this is the only location filter left.
	Place          string
	MentionedUsers []string // screen names without the @
	Filters        []SearchFilter
	ExcludeFilters []SearchFilter
	URLs           []string // only tweets containing these URLs
	Since          string   // YYYY-MM-DD, inclusive
	Until          string   // YYYY-MM-DD, exclusive
	Positive       bool     // positive sentiment, ":)"
	Negative       bool     // negative sentiment, ":("
	Question       bool     // tweets asking a question
}

// BuildQuery appends the operators in opts to text and returns the query for
// SearchTweet.
func BuildQuery(text string, opts *SearchOptions) string {
	var o SearchOptions
	if opts != nil {
		o = *opts
	}
	var b strings.Builder
	b.WriteString(text)
	// each writes " <prefix>v<suffix>" for every value, joined by sep.
	each := func(vals []string, prefix, suffix, sep string) {
		for i, v := range vals {
			if i > 0 {
				b.WriteString(sep)
			} else {
				b.WriteString(" ")
			}
			b.WriteString(prefix + v + suffix)
		}
	}
	one := func(prefix, v, suffix string) {
		if v != "" {
			b.WriteString(" " + prefix + v + suffix)
		}
	}
	filters := func(fs []SearchFilter) []string {
		out := make([]string, len(fs))
		for i, f := range fs {
			out[i] = string(f)
		}
		return out
	}

	each(o.ExactPhrases, `"`, `"`, " ")
	each(o.OrKeywords, "", "", " OR ")
	each(o.ExcludeKeywords, `-"`, `"`, " ")
	each(o.Hashtags, "#", "", " ")
	one("from:", o.FromUser, "")
	one("to:", o.ToUser, "")
	one(`place:"`, o.Place, `"`)
	each(o.MentionedUsers, "@", "", " ")
	each(filters(o.Filters), "filter:", "", " ")
	each(filters(o.ExcludeFilters), "-filter:", "", " ")
	each(o.URLs, "url:", "", " ")
	one("since:", o.Since, "")
	one("until:", o.Until, "")
	if o.Positive {
		b.WriteString(" :)")
	}
	if o.Negative {
		b.WriteString(" :(")
	}
	if o.Question {
		b.WriteString(" ?")
	}
	return b.String()
}

// SearchTweetsByDate searches tweets posted within a date range: since is
// inclusive, until exclusive, both YYYY-MM-DD. An empty product searches the
// Latest tab; a count of 0 asks for 20.
func (c *Client) SearchTweetsByDate(ctx context.Context, query, since, until string, product SearchProduct, count int, cursor string) (*Result[*Tweet], error) {
	if product == "" {
		product = SearchLatest
	}
	return c.SearchTweet(ctx, BuildQuery(query, &SearchOptions{Since: since, Until: until}), product, count, cursor)
}

// GetUserMentions returns the latest tweets mentioning a user. screenName
// may carry a leading @; a count of 0 asks for 20.
//
// Unlike the notifications timeline this works for any account - it is a
// search, so it only reaches tweets the search index still holds.
func (c *Client) GetUserMentions(ctx context.Context, screenName string, count int, cursor string) (*Result[*Tweet], error) {
	handle := strings.TrimLeft(screenName, "@")
	// This searches for the literal text "@handle", so a user id would
	// become the query "@1234567890": it matches nothing and comes back as
	// an ordinary empty page that looks like "nobody mentioned them".
	if handle != "" && strings.Trim(handle, "0123456789") == "" {
		return nil, fmt.Errorf("twitg0: screenName must be a handle, not a user id: %q; resolve it first with GetUserByID", handle)
	}
	return c.SearchTweet(ctx, "@"+handle, SearchLatest, count, cursor)
}
