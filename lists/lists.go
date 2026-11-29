package lists

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// List is an X list.
type List struct {
	ID string
	// CreatedAt is the creation time as X sent it: an epoch in milliseconds
	// or, at times, seconds. See CreatedAtTime.
	CreatedAt     int64
	DefaultBanner map[string]any // media info of the stock banner
	// Banner is the media info of the custom banner, or DefaultBanner when
	// none is set.
	Banner          map[string]any
	Description     string
	Following       bool // the viewer follows the list
	IsMember        bool // the viewer is a member of the list
	MemberCount     int
	Mode            string // "Private" or "Public"
	Muting          bool
	Name            string
	Pinning         bool
	SubscriberCount int

	// Raw is the payload the list was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

// newList builds a List, or returns nil for a list X did not resolve.
//
// A deleted or unknown id gets a shell back that still carries the id it was
// asked about and nothing else, which would read as a real, empty list.
// `name` is the marker: every list X actually resolves has one.
func newList(c *twitg0.Client, data map[string]any) *List {
	id := jsonx.Str(data, "id_str")
	if id == "" || !jsonx.Has(data, "name") {
		return nil
	}
	l := &List{
		client:          c,
		Raw:             data,
		ID:              id,
		CreatedAt:       jsonx.Int(data, "created_at"),
		DefaultBanner:   jsonx.Map(data, "default_banner_media", "media_info"),
		Description:     jsonx.Str(data, "description"),
		Following:       jsonx.Bool(data, "following"),
		IsMember:        jsonx.Bool(data, "is_member"),
		MemberCount:     int(jsonx.Int(data, "member_count")),
		Mode:            jsonx.Str(data, "mode"),
		Muting:          jsonx.Bool(data, "muting"),
		Name:            jsonx.Str(data, "name"),
		Pinning:         jsonx.Bool(data, "pinning"),
		SubscriberCount: int(jsonx.Int(data, "subscriber_count")),
	}
	l.Banner = l.DefaultBanner
	if custom := jsonx.Map(data, "custom_banner_media", "media_info"); custom != nil {
		l.Banner = custom
	}
	return l
}

// CreatedAtTime is the creation time of the list; the zero time when X did
// not send one.
func (l *List) CreatedAtTime() time.Time {
	// Lists carry created_at as an epoch, not the "Wed Oct 10 20:19:24
	// +0000 2018" string tweets and users use.
	switch n := l.CreatedAt; {
	case n == 0:
		return jsonx.ParseTime(jsonx.Str(l.Raw, "created_at"))
	case n > 100_000_000_000:
		// X has shipped seconds and milliseconds at different times;
		// anything past ~5138 AD in seconds is really milliseconds.
		return time.UnixMilli(n).UTC()
	default:
		return time.Unix(n, 0).UTC()
	}
}

func (l *List) String() string { return `<List id="` + l.ID + `">` }

// EditBanner sets the banner image of the list to an uploaded media.
func (l *List) EditBanner(ctx context.Context, mediaID string) error {
	return EditBanner(ctx, l.client, l.ID, mediaID)
}

// DeleteBanner removes the custom banner of the list.
func (l *List) DeleteBanner(ctx context.Context) error {
	return DeleteBanner(ctx, l.client, l.ID)
}

// Edit changes the list and returns the updated list.
func (l *List) Edit(ctx context.Context, update ListUpdate) (*List, error) {
	return Edit(ctx, l.client, l.ID, update)
}

// AddMember adds a user to the list and returns the updated list.
func (l *List) AddMember(ctx context.Context, userID string) (*List, error) {
	return AddMember(ctx, l.client, l.ID, userID)
}

// RemoveMember removes a user from the list and returns the updated list.
func (l *List) RemoveMember(ctx context.Context, userID string) (*List, error) {
	return RemoveMember(ctx, l.client, l.ID, userID)
}

// GetTweets retrieves the tweets of the list; a count of 0 asks for 20.
func (l *List) GetTweets(ctx context.Context, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return GetTweets(ctx, l.client, l.ID, count, cursor)
}

// GetMembers retrieves the members of the list; a count of 0 asks for 20.
func (l *List) GetMembers(ctx context.Context, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return GetMembers(ctx, l.client, l.ID, count, cursor)
}

// GetSubscribers retrieves the subscribers of the list; a count of 0 asks
// for 20.
func (l *List) GetSubscribers(ctx context.Context, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return GetSubscribers(ctx, l.client, l.ID, count, cursor)
}

// Update refreshes the list in place.
func (l *List) Update(ctx context.Context) error {
	fresh, err := Get(ctx, l.client, l.ID)
	if err != nil {
		return err
	}
	*l = *fresh
	return nil
}

// listOrNotFound builds the list at data, or reports ErrNotFound for a list
// X did not resolve.
func listOrNotFound(c *twitg0.Client, data map[string]any) (*List, error) {
	if l := newList(c, data); l != nil {
		return l, nil
	}
	return nil, core.NewErr(twitg0.ErrNotFound, "the list does not exist")
}

// listInResponse returns the first `list` object of a list document and
// whether the response has that key at all, like twifork's find_dict.
func listInResponse(resp any) (data map[string]any, found bool) {
	all := jsonx.FindAll(resp, "list", true)
	if len(all) == 0 {
		return nil, false
	}
	data, _ = all[0].(map[string]any)
	return data, true
}

// listInEntry returns the list a timeline entry or module cell carries, or
// nil.
func listInEntry(entry any) map[string]any {
	return jsonx.FindFirstMap(entry, "list")
}

// CreateListOptions are the optional settings of Create.
type CreateListOptions struct {
	Description string
	IsPrivate   bool // private instead of public
}

// Create creates a list; opts may be nil for a public list without a
// description. It returns ErrNotFound when X answers without the new list.
func Create(ctx context.Context, c *twitg0.Client, name string, opts *CreateListOptions) (*List, error) {
	if opts == nil {
		opts = &CreateListOptions{}
	}
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLCreateList,
		core.Vars{"isPrivate": opts.IsPrivate, "name": name, "description": opts.Description}, api.CreateListFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, _ := listInResponse(resp)
	return listOrNotFound(c, data)
}

// Delete deletes a list.
func Delete(ctx context.Context, c *twitg0.Client, listID string) error {
	return core.From(c).Mutate(ctx, api.GQLDeleteList, core.Vars{"listId": listID}, api.CreateListFeatures)
}

// EditBanner sets the banner image of a list to an uploaded media.
func EditBanner(ctx context.Context, c *twitg0.Client, listID, mediaID string) error {
	return core.From(c).Mutate(ctx, api.GQLEditListBanner, core.Vars{"listId": listID, "mediaId": mediaID}, api.ListFeatures)
}

// DeleteBanner removes the custom banner of a list.
func DeleteBanner(ctx context.Context, c *twitg0.Client, listID string) error {
	return core.From(c).Mutate(ctx, api.GQLDeleteListBanner, core.Vars{"listId": listID}, api.ListFeatures)
}

// ListUpdate selects what Edit changes. A nil field keeps its current
// value.
type ListUpdate struct {
	Name        *string
	Description *string
	IsPrivate   *bool // true makes the list private, false public
}

// Edit changes the name, description or visibility of a list and returns
// the updated list, or ErrNotFound when X answers without it.
func Edit(ctx context.Context, c *twitg0.Client, listID string, update ListUpdate) (*List, error) {
	v := core.Vars{"listId": listID}
	if update.Name != nil {
		v["name"] = *update.Name
	}
	if update.Description != nil {
		v["description"] = *update.Description
	}
	if update.IsPrivate != nil {
		v["isPrivate"] = *update.IsPrivate
	}
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLUpdateList, v, api.ListFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, _ := listInResponse(resp)
	return listOrNotFound(c, data)
}

// AddMember adds a user to a list and returns the updated list.
func AddMember(ctx context.Context, c *twitg0.Client, listID, userID string) (*List, error) {
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLListAddMember, core.Vars{"listId": listID, "userId": userID}, api.ListFeatures, nil)
	if err != nil {
		return nil, err
	}
	return listMemberResult(c, resp)
}

// RemoveMember removes a user from a list and returns the updated list.
func RemoveMember(ctx context.Context, c *twitg0.Client, listID, userID string) (*List, error) {
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLListRemoveMember, core.Vars{"listId": listID, "userId": userID}, api.ListFeatures, nil)
	if err != nil {
		return nil, err
	}
	if err := core.FatalBodyError(resp, "list", "failed to remove the list member"); err != nil {
		return nil, err
	}
	return listMemberResult(c, resp)
}

// listMemberResult reads the list a membership mutation answers with, which
// sits under data.list.
func listMemberResult(c *twitg0.Client, resp any) (*List, error) {
	data := jsonx.Map(resp, "data", "list")
	if data == nil {
		return nil, core.MissingError(resp, twitg0.ErrNotFound, "the list does not exist")
	}
	return listOrNotFound(c, data)
}

// GetAll retrieves the lists the authenticated account owns or follows. A
// count of 0 asks for 100.
func GetAll(ctx context.Context, c *twitg0.Client, count int, cursor string) (*twitg0.Result[*List], error) {
	count = core.CountOr(count, 100)
	v := core.Vars{"count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLListManagementPaceTimeline, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	// X can answer with a viewer shell and an error instead of the timeline
	// (seen: code 214, a strato DecodeException). `data` is not empty there,
	// so without this the failure reads as "you own no lists".
	if err := core.FatalBodyError(resp, "entries", "failed to retrieve the lists"); err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	if len(entries) == 0 {
		return core.EmptyResult[*List](), nil
	}
	var lists []*List
	for _, item := range listSecondModule(entries) {
		// A cell can carry a `list` X did not resolve; newList skips it
		// rather than losing the rest of the page with it.
		if l := newList(c, jsonx.Map(item, "item", "itemContent", "list")); l != nil {
			lists = append(lists, l)
		}
	}
	// A page that yields no lists is not the end of the collection - X pads
	// this module with suggestion and empty-state cells - so the cursor is
	// handed back whatever the page held.
	next := jsonx.CursorAt(entries, -1)
	return core.NewResult(lists, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*List], error) {
		return GetAll(ctx, c, count, cur)
	}), nil
}

// listSecondModule returns the cells of the second `items` list of the lists
// page, wherever it sits, like twifork. The page leads with a "lists to
// follow" suggestion module; the account's own and followed lists are in the
// one after it. A page with fewer than two yields none.
func listSecondModule(entries []any) []any {
	var modules [][]any
	for _, v := range jsonx.FindAll(entries, "items", false) {
		if items, ok := v.([]any); ok {
			modules = append(modules, items)
		}
	}
	if len(modules) < 2 {
		return nil
	}
	return modules[1]
}

// Get fetches a list by id. It returns ErrNotFound for a deleted or unknown
// list, and a plain error when X answers without any list at all.
func Get(ctx context.Context, c *twitg0.Client, listID string) (*List, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLListByRestId, core.Vars{"listId": listID}, api.ListFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, found := listInResponse(resp)
	if !found {
		return nil, fmt.Errorf("twitg0: invalid list id: %s", listID)
	}
	return listOrNotFound(c, data)
}

// listConversationIDs returns every tweet id of a conversation module, when
// X ships them.
func listConversationIDs(content map[string]any) []string {
	return jsonx.Strs(content, "metadata", "conversationMetadata", "allTweetIds")
}

// GetTweets retrieves the tweets of a list, newest first. A count of 0 asks
// for 20. A response without a timeline - what X sends for a list that does
// not exist - is an error on every page, the first or a later one.
func GetTweets(ctx context.Context, c *twitg0.Client, listID string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{"listId": listID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLListLatestTweetsTimeline, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	entries, ok := jsonx.FindFirst(resp, "entries").([]any)
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid list id: %s", listID)
	}
	var tweetsList []*tweets.Tweet
	for _, entry := range entries {
		id := jsonx.Str(entry, "entryId")
		switch {
		case strings.HasPrefix(id, "tweet"):
			if t := tweets.FromData(c, entry); t != nil {
				tweetsList = append(tweetsList, t)
			}
		case strings.HasPrefix(id, "list-conversation"):
			// A reply chain arrives as one module holding several tweets.
			content := jsonx.Map(entry, "content")
			ids := listConversationIDs(content)
			for _, sub := range jsonx.Slice(content, "items") {
				if t := tweets.FromData(c, sub); t != nil {
					t.ConversationIDs = ids
					tweetsList = append(tweetsList, t)
				}
			}
		}
	}
	return core.NewResult(tweetsList, count, jsonx.LastCursor(entries), "", func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return GetTweets(ctx, c, listID, count, cur)
	}), nil
}

// listUsers retrieves one page of the users attached to a list; a count of 0
// asks for 20.
func listUsers(ctx context.Context, c *twitg0.Client, endpoint, listID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{"listId": listID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	// X omits the bottom cursor on the last page, which ends the walk.
	var next string
	var usersList []*users.User
	for _, entry := range jsonx.FindFirstSlice(resp, "entries") {
		id := jsonx.Str(entry, "entryId")
		if strings.HasPrefix(id, "cursor-bottom") {
			next = jsonx.Str(entry, "content", "value")
			break
		}
		if !strings.HasPrefix(id, "user") {
			continue
		}
		// An entry X could not resolve (deleted or restricted user)
		// arrives without `result`.
		if data := userResult(entry); data != nil {
			usersList = append(usersList, users.Parse(c, data))
		}
	}
	return core.NewResult(usersList, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*users.User], error) {
		return listUsers(ctx, c, endpoint, listID, count, cur)
	}), nil
}

// GetMembers retrieves the members of a list; a count of 0 asks for 20.
func GetMembers(ctx context.Context, c *twitg0.Client, listID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return listUsers(ctx, c, api.GQLListMembers, listID, count, cursor)
}

// GetSubscribers retrieves the subscribers of a list; a count of 0 asks for
// 20.
func GetSubscribers(ctx context.Context, c *twitg0.Client, listID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return listUsers(ctx, c, api.GQLListSubscribers, listID, count, cursor)
}

// Search searches lists; a count of 0 asks for 20.
func Search(ctx context.Context, c *twitg0.Client, query string, count int, cursor string) (*twitg0.Result[*List], error) {
	count = core.CountOr(count, 20)
	resp, err := core.From(c).SearchTimeline(ctx, query, "Lists", count, cursor)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	// The results are one module: the first page ships it whole, later
	// pages only add items to it.
	var items []any
	if cursor == "" {
		items = jsonx.Slice(entries, 0, "content", "items")
	} else {
		items = jsonx.FindFirstSlice(resp, "moduleItems")
	}
	var lists []*List
	for _, item := range items {
		if l := newList(c, jsonx.Map(item, "item", "itemContent", "list")); l != nil {
			lists = append(lists, l)
		}
	}
	return core.NewResult(lists, count, jsonx.LastCursor(entries), "", func(ctx context.Context, cur string) (*twitg0.Result[*List], error) {
		return Search(ctx, c, query, count, cur)
	}), nil
}

// GetUserLists lists the lists a user owns or subscribes to. Unlike the
// logged in account's own lists, this reads anybody's public ones. A count of
// 0 asks for 100.
func GetUserLists(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*List], error) {
	count = core.CountOr(count, 100)
	v := core.Vars{"userId": userID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLCombinedLists, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	var listsList []*List
	var next string
	for _, entry := range jsonx.FindFirstSlice(resp, "entries") {
		if strings.HasPrefix(jsonx.Str(entry, "entryId"), "cursor-bottom") {
			next = jsonx.Str(entry, "content", "value")
			continue
		}
		// A list X did not resolve comes back as a shell with at most its
		// id; newList drops it, which costs the entry and not the rest of
		// the page.
		if l := newList(c, listInEntry(entry)); l != nil {
			listsList = append(listsList, l)
		}
	}
	// X treats count as a hint here too; NewResult keeps the surplus.
	return core.NewResult(listsList, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*List], error) {
		return GetUserLists(ctx, c, userID, count, cur)
	}), nil
}

// userResult returns the user result a timeline entry carries, or nil. The
// known paths come before the generic search: a promoted account also
// carries promotedMetadata.advertiser_results.result, which a search in
// document order reaches before user_results.
func userResult(entry any) map[string]any {
	for _, path := range [][]any{
		{"content", "itemContent", "user_results", "result"},
		{"item", "itemContent", "user_results", "result"},
		{"itemContent", "user_results", "result"},
		{"user_results", "result"},
	} {
		if r := jsonx.Map(entry, path...); r != nil {
			return r
		}
	}
	return jsonx.FindFirstMap(entry, "result")
}
