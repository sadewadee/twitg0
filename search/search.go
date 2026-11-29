package search

import (
	"context"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// Product selects the tab of a tweet search.
type Product string

const (
	Top    Product = "Top"
	Latest Product = "Latest"
	Media  Product = "Media"
)

// defaultCount is the page size a search asks for when count is not set.
const defaultCount = 20

// capitalize upper-cases the first letter and lower-cases the rest, so
// "media" and "MEDIA" both name the Media tab (Python's str.capitalize).
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}

// Tweets searches tweets. product is matched case-insensitively. count is
// between 1 and 20, and 0 asks for 20; pass "" as cursor for the first page
// and use Result.Next for the following ones.
func Tweets(ctx context.Context, c *twitg0.Client, query string, product Product, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	product = Product(capitalize(string(product)))
	if count <= 0 {
		count = defaultCount
	}
	resp, err := core.From(c).SearchTimeline(ctx, query, string(product), count, cursor)
	if err != nil {
		return nil, err
	}
	instructions := jsonx.FindFirstSlice(resp, "instructions")
	if len(instructions) == 0 {
		return core.EmptyResult[*tweets.Tweet](), nil
	}

	var items []any
	if product == Media && cursor != "" {
		items = jsonx.FindFirstSlice(instructions, "moduleItems")
	} else {
		items = jsonx.FindFirstSlice(instructions, "entries")
		if product == Media {
			items = jsonx.Slice(items, 0, "content", "items")
		}
	}

	var next, prev string
	var tweetsList []*tweets.Tweet
	for _, item := range items {
		id := jsonx.Str(item, "entryId")
		switch {
		case strings.HasPrefix(id, "cursor-bottom"):
			next = jsonx.Str(item, "content", "value")
		case strings.HasPrefix(id, "cursor-top"):
			prev = jsonx.Str(item, "content", "value")
		case strings.HasPrefix(id, "tweet"), strings.HasPrefix(id, "search-grid"):
			if t := tweets.FromData(c, item); t != nil {
				tweetsList = append(tweetsList, t)
			}
		}
	}
	if next == "" {
		if product == Media {
			entries := jsonx.FindFirstSlice(instructions, "entries")
			next = jsonx.LastCursor(entries)
			prev = jsonx.CursorAt(entries, -2)
		} else {
			// Later pages carry their cursors in replace-entry
			// instructions at the end of the list. An instruction without
			// an `entry` (TerminateTimeline) simply has no cursor.
			next = jsonx.Str(instructions, -1, "entry", "content", "value")
			prev = jsonx.Str(instructions, -2, "entry", "content", "value")
		}
	}
	return core.NewResult(tweetsList, count, next, prev, func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return Tweets(ctx, c, query, product, count, cur)
	}), nil
}

// userResult is the user carried by a People search entry, or nil for an
// entry X could not resolve (deleted or restricted user), which arrives
// without `result`. The known path is read before the generic search: a
// promoted account also carries promotedMetadata.advertiser_results.result,
// which the generic search could reach first.
func userResult(entry any) map[string]any {
	if r := jsonx.Map(entry, "content", "itemContent", "user_results", "result"); r != nil {
		return r
	}
	return jsonx.FindFirstMap(entry, "result")
}

// Users searches accounts. A count of 0 asks for 20; pass "" as cursor for
// the first page and use Result.Next for the following ones.
func Users(ctx context.Context, c *twitg0.Client, query string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	if count <= 0 {
		count = defaultCount
	}
	resp, err := core.From(c).SearchTimeline(ctx, query, "People", count, cursor)
	if err != nil {
		return nil, err
	}
	items := jsonx.FindFirstSlice(resp, "entries")
	var usersList []*users.User
	for _, item := range items {
		if !jsonx.Has(item, "content", "itemContent") {
			continue
		}
		if data := userResult(item); data != nil {
			usersList = append(usersList, users.Parse(c, data))
		}
	}
	return core.NewResult(usersList, count, jsonx.LastCursor(items), "", func(ctx context.Context, cur string) (*twitg0.Result[*users.User], error) {
		return Users(ctx, c, query, count, cur)
	}), nil
}
