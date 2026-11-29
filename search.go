package twitg0

import (
	"context"
	"strings"
)

// SearchProduct selects the tab of a tweet search.
type SearchProduct string

const (
	SearchTop    SearchProduct = "Top"
	SearchLatest SearchProduct = "Latest"
	SearchMedia  SearchProduct = "Media"
)

// searchDefaultCount is the page size a search asks for when count is not
// set.
const searchDefaultCount = 20

// searchCapitalize upper-cases the first letter and lower-cases the rest,
// so "media" and "MEDIA" both name the Media tab.
func searchCapitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}

func (c *Client) searchTimeline(ctx context.Context, query, product string, count int, cursor string) (any, error) {
	v := vars{
		"rawQuery":              query,
		"count":                 count,
		"querySource":           "typed_query",
		"product":               product,
		"withGrokTranslatedBio": true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlSearchTimeline, v, searchTimelineFeatures, nil)
	return resp, err
}

// SearchTweet searches tweets. product is matched case-insensitively. count
// is between 1 and 20, and 0 asks for 20; pass "" as cursor for the first
// page and use Result.Next for the following ones.
func (c *Client) SearchTweet(ctx context.Context, query string, product SearchProduct, count int, cursor string) (*Result[*Tweet], error) {
	product = SearchProduct(searchCapitalize(string(product)))
	if count <= 0 {
		count = searchDefaultCount
	}
	resp, err := c.searchTimeline(ctx, query, string(product), count, cursor)
	if err != nil {
		return nil, err
	}
	// `instructions`, `entries` and `moduleItems` are looked up by name: no
	// two sibling objects of a search response carry the same one, so the
	// order siblings are visited in does not matter here.
	instructions := findFirstSlice(resp, "instructions")
	if len(instructions) == 0 {
		return emptyResult[*Tweet](), nil
	}

	var items []any
	if product == SearchMedia && cursor != "" {
		items = findFirstSlice(instructions, "moduleItems")
	} else {
		items = findFirstSlice(instructions, "entries")
		if product == SearchMedia {
			// The first Media page is one grid module among the entries.
			items = getSlice(items, 0, "content", "items")
		}
	}

	var next, prev string
	var tweets []*Tweet
	for _, item := range items {
		id := getStr(item, "entryId")
		switch {
		case strings.HasPrefix(id, "cursor-bottom"):
			next = getStr(item, "content", "value")
		case strings.HasPrefix(id, "cursor-top"):
			prev = getStr(item, "content", "value")
		case strings.HasPrefix(id, "tweet"), strings.HasPrefix(id, "search-grid"):
			if t := tweetFromData(c, item); t != nil {
				tweets = append(tweets, t)
			}
		}
	}
	if next == "" {
		if product == SearchMedia {
			entries := findFirstSlice(instructions, "entries")
			next = lastCursor(entries)
			prev = cursorAt(entries, -2)
		} else {
			// Later pages carry their cursors in replace-entry
			// instructions at the end of the list. An instruction without
			// an `entry` (TerminateTimeline) simply has no cursor.
			next = getStr(instructions, -1, "entry", "content", "value")
			prev = getStr(instructions, -2, "entry", "content", "value")
		}
	}
	// X treats count as a hint here too; newResult trims and hands the
	// surplus back through Next.
	return newResult(tweets, count, next, prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.SearchTweet(ctx, query, product, count, cur)
	}), nil
}

// searchUserResult is the user carried by a People search entry, or nil for
// an entry X could not resolve (deleted or restricted user), which arrives
// without `result`.
//
// The known path is read before the generic search: Go maps lose JSON key
// order, and a promoted account also carries
// promotedMetadata.advertiser_results.result, which a sorted-key search
// reaches before user_results - returning the advertiser instead of the
// account the entry is about.
func searchUserResult(entry any) map[string]any {
	if r := getMap(entry, "content", "itemContent", "user_results", "result"); r != nil {
		return r
	}
	return findFirstMap(entry, "result")
}

// SearchUser searches accounts. A count of 0 asks for 20; pass "" as cursor
// for the first page and use Result.Next for the following ones.
func (c *Client) SearchUser(ctx context.Context, query string, count int, cursor string) (*Result[*User], error) {
	if count <= 0 {
		count = searchDefaultCount
	}
	resp, err := c.searchTimeline(ctx, query, "People", count, cursor)
	if err != nil {
		return nil, err
	}
	items := findFirstSlice(resp, "entries")
	var users []*User
	for _, item := range items {
		if !has(item, "content", "itemContent") {
			continue
		}
		if data := searchUserResult(item); data != nil {
			users = append(users, newUser(c, data))
		}
	}
	return newResult(users, count, lastCursor(items), "", func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.SearchUser(ctx, query, count, cur)
	}), nil
}
