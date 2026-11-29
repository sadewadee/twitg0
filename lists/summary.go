package lists

import (
	"context"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// ListSummary is a list as it appears among a user's lists: just enough to
// name it. Raw holds the full list payload.
type ListSummary struct {
	ID   string
	Name string

	// Raw is the payload the summary was built from.
	Raw map[string]any `json:"-"`
}

func (l *ListSummary) String() string { return `<ListSummary id="` + l.ID + `">` }

// GetUserLists lists the lists a user owns or subscribes to. Unlike the
// logged in account's own lists, this reads anybody's public ones.
func GetUserLists(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*ListSummary], error) {
	v := core.Vars{"userId": userID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLCombinedLists, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	var listsList []*ListSummary
	var next string
	for _, entry := range jsonx.FindFirstSlice(resp, "entries") {
		if strings.HasPrefix(jsonx.Str(entry, "entryId"), "cursor-bottom") {
			next = jsonx.Str(entry, "content", "value")
			continue
		}
		data := jsonx.Map(entry, "content", "itemContent", "list")
		if data == nil {
			data = jsonx.FindFirstMap(entry, "list")
		}
		// A list X did not resolve comes back as a shell with at most its
		// id; that costs the entry, not the rest of the page. `name` is the
		// marker: every list X actually resolves has one.
		if jsonx.Str(data, "id_str") == "" || !jsonx.Has(data, "name") {
			continue
		}
		listsList = append(listsList, &ListSummary{ID: jsonx.Str(data, "id_str"), Name: jsonx.Str(data, "name"), Raw: data})
	}
	// X treats count as a hint here too; newResult keeps the surplus.
	return core.NewResult(listsList, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*ListSummary], error) {
		return GetUserLists(ctx, c, userID, count, cur)
	}), nil
}
