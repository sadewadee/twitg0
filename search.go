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

// SearchTweet searches tweets. count is between 1 and 20; pass "" as cursor
// for the first page and use Result.Next for the following ones.
func (c *Client) SearchTweet(ctx context.Context, query string, product SearchProduct, count int, cursor string) (*Result[*Tweet], error) {
	resp, err := c.searchTimeline(ctx, query, string(product), count, cursor)
	if err != nil {
		return nil, err
	}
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
			// instructions at the end of the list.
			next = getStr(instructions, -1, "entry", "content", "value")
			prev = getStr(instructions, -2, "entry", "content", "value")
		}
	}
	return newResult(tweets, count, next, prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.SearchTweet(ctx, query, product, count, cur)
	}), nil
}

// SearchUser searches accounts.
func (c *Client) SearchUser(ctx context.Context, query string, count int, cursor string) (*Result[*User], error) {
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
		// An entry X could not resolve (deleted or restricted user)
		// arrives without `result`.
		if data := findFirstMap(item, "result"); data != nil {
			users = append(users, newUser(c, data))
		}
	}
	return newResult(users, count, lastCursor(items), "", func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.SearchUser(ctx, query, count, cur)
	}), nil
}
