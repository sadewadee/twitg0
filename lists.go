package twitg0

import (
	"context"
	"fmt"
	"strings"
	"time"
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

	client *Client
}

// newList builds a List, or returns nil for a list X did not resolve.
//
// A deleted or unknown id gets a shell back that still carries the id it was
// asked about and nothing else, which would read as a real, empty list.
// `name` is the marker: every list X actually resolves has one.
func newList(c *Client, data map[string]any) *List {
	id := getStr(data, "id_str")
	if id == "" || !has(data, "name") {
		return nil
	}
	l := &List{
		client:          c,
		Raw:             data,
		ID:              id,
		CreatedAt:       getInt(data, "created_at"),
		DefaultBanner:   getMap(data, "default_banner_media", "media_info"),
		Description:     getStr(data, "description"),
		Following:       getBool(data, "following"),
		IsMember:        getBool(data, "is_member"),
		MemberCount:     int(getInt(data, "member_count")),
		Mode:            getStr(data, "mode"),
		Muting:          getBool(data, "muting"),
		Name:            getStr(data, "name"),
		Pinning:         getBool(data, "pinning"),
		SubscriberCount: int(getInt(data, "subscriber_count")),
	}
	l.Banner = l.DefaultBanner
	if custom := getMap(data, "custom_banner_media", "media_info"); custom != nil {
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
		return parseTime(getStr(l.Raw, "created_at"))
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
	return l.client.EditListBanner(ctx, l.ID, mediaID)
}

// DeleteBanner removes the custom banner of the list.
func (l *List) DeleteBanner(ctx context.Context) error {
	return l.client.DeleteListBanner(ctx, l.ID)
}

// Edit changes the list and returns the updated list.
func (l *List) Edit(ctx context.Context, update ListUpdate) (*List, error) {
	return l.client.EditList(ctx, l.ID, update)
}

// AddMember adds a user to the list and returns the updated list.
func (l *List) AddMember(ctx context.Context, userID string) (*List, error) {
	return l.client.AddListMember(ctx, l.ID, userID)
}

// RemoveMember removes a user from the list and returns the updated list.
func (l *List) RemoveMember(ctx context.Context, userID string) (*List, error) {
	return l.client.RemoveListMember(ctx, l.ID, userID)
}

// GetTweets retrieves the tweets of the list; a count of 0 asks for 20.
func (l *List) GetTweets(ctx context.Context, count int, cursor string) (*Result[*Tweet], error) {
	return l.client.GetListTweets(ctx, l.ID, count, cursor)
}

// GetMembers retrieves the members of the list; a count of 0 asks for 20.
func (l *List) GetMembers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	return l.client.GetListMembers(ctx, l.ID, count, cursor)
}

// GetSubscribers retrieves the subscribers of the list; a count of 0 asks
// for 20.
func (l *List) GetSubscribers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	return l.client.GetListSubscribers(ctx, l.ID, count, cursor)
}

// Update refreshes the list in place.
func (l *List) Update(ctx context.Context) error {
	fresh, err := l.client.GetList(ctx, l.ID)
	if err != nil {
		return err
	}
	*l = *fresh
	return nil
}

// listOrNotFound builds the list at data, or reports ErrNotFound for a list
// X did not resolve.
func (c *Client) listOrNotFound(data map[string]any) (*List, error) {
	if l := newList(c, data); l != nil {
		return l, nil
	}
	return nil, newErr(ErrNotFound, "the list does not exist")
}

// listInResponse returns the `list` object of a list document and whether
// the response has that key at all.
//
// Every list document answers under data.list, so that is read first: a
// list also embeds objects of its own, and a search that visits keys in
// sorted order must not be left to pick among them.
func listInResponse(resp any) (data map[string]any, found bool) {
	if m := getMap(resp, "data", "list"); m != nil {
		return m, true
	}
	all := findAll(resp, "list", true)
	if len(all) == 0 {
		return nil, false
	}
	data, _ = all[0].(map[string]any)
	return data, true
}

// listInEntry returns the list a timeline entry or module cell carries, or
// nil. The known paths come before the generic search for the reason given
// at listInResponse.
func listInEntry(entry any) map[string]any {
	for _, path := range [][]any{
		{"content", "itemContent", "list"},
		{"item", "itemContent", "list"},
	} {
		if m := getMap(entry, path...); m != nil {
			return m
		}
	}
	return findFirstMap(entry, "list")
}

// CreateListOptions are the optional settings of CreateList.
type CreateListOptions struct {
	Description string
	IsPrivate   bool // private instead of public
}

// CreateList creates a list; opts may be nil for a public list without a
// description. It returns ErrNotFound when X answers without the new list.
func (c *Client) CreateList(ctx context.Context, name string, opts *CreateListOptions) (*List, error) {
	if opts == nil {
		opts = &CreateListOptions{}
	}
	resp, _, err := c.gqlPost(ctx, gqlCreateList,
		vars{"isPrivate": opts.IsPrivate, "name": name, "description": opts.Description}, createListFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, _ := listInResponse(resp)
	return c.listOrNotFound(data)
}

// DeleteList deletes a list. Only a failed request is an error: X answers
// 200 for a list that is already gone.
func (c *Client) DeleteList(ctx context.Context, listID string) error {
	return c.blcPost(ctx, gqlDeleteList, vars{"listId": listID}, createListFeatures)
}

// EditListBanner sets the banner image of a list to an uploaded media. Only
// a failed request is an error.
func (c *Client) EditListBanner(ctx context.Context, listID, mediaID string) error {
	return c.blcPost(ctx, gqlEditListBanner, vars{"listId": listID, "mediaId": mediaID}, listFeatures)
}

// DeleteListBanner removes the custom banner of a list. Only a failed
// request is an error.
func (c *Client) DeleteListBanner(ctx context.Context, listID string) error {
	return c.blcPost(ctx, gqlDeleteListBanner, vars{"listId": listID}, listFeatures)
}

// ListUpdate selects what EditList changes. A nil field keeps its current
// value.
type ListUpdate struct {
	Name        *string
	Description *string
	IsPrivate   *bool // true makes the list private, false public
}

// EditList changes the name, description or visibility of a list and returns
// the updated list, or ErrNotFound when X answers without it.
func (c *Client) EditList(ctx context.Context, listID string, update ListUpdate) (*List, error) {
	v := vars{"listId": listID}
	if update.Name != nil {
		v["name"] = *update.Name
	}
	if update.Description != nil {
		v["description"] = *update.Description
	}
	if update.IsPrivate != nil {
		v["isPrivate"] = *update.IsPrivate
	}
	resp, _, err := c.gqlPost(ctx, gqlUpdateList, v, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, _ := listInResponse(resp)
	return c.listOrNotFound(data)
}

// AddListMember adds a user to a list and returns the updated list.
func (c *Client) AddListMember(ctx context.Context, listID, userID string) (*List, error) {
	resp, _, err := c.gqlPost(ctx, gqlListAddMember, vars{"listId": listID, "userId": userID}, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	return c.listMemberResult(resp)
}

// RemoveListMember removes a user from a list and returns the updated list.
func (c *Client) RemoveListMember(ctx context.Context, listID, userID string) (*List, error) {
	resp, _, err := c.gqlPost(ctx, gqlListRemoveMember, vars{"listId": listID, "userId": userID}, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	if err := fatalBodyError(resp, "list", "failed to remove the list member"); err != nil {
		return nil, err
	}
	return c.listMemberResult(resp)
}

// listMemberResult reads the list a membership mutation answers with.
func (c *Client) listMemberResult(resp any) (*List, error) {
	data := getMap(resp, "data", "list")
	if data == nil {
		return nil, blcMissing(resp, ErrNotFound, "the list does not exist")
	}
	return c.listOrNotFound(data)
}

// GetLists retrieves the lists the authenticated account owns or follows. A
// count of 0 asks for 100.
func (c *Client) GetLists(ctx context.Context, count int, cursor string) (*Result[*List], error) {
	count = blcCount(count, 100)
	v := vars{"count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlListManagementPaceTimeline, v, features, nil)
	if err != nil {
		return nil, err
	}
	// X can answer with a viewer shell and an error instead of the timeline
	// (seen: code 214, a strato DecodeException). `data` is not empty there,
	// so without this the failure reads as "you own no lists".
	if err := fatalBodyError(resp, "entries", "failed to retrieve the lists"); err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	if len(entries) == 0 {
		return emptyResult[*List](), nil
	}
	var lists []*List
	for _, item := range listSecondModule(entries) {
		// A cell can carry a `list` X did not resolve; newList skips it
		// rather than losing the rest of the page with it.
		if l := newList(c, getMap(item, "item", "itemContent", "list")); l != nil {
			lists = append(lists, l)
		}
	}
	// A page that yields no lists is not the end of the collection - X pads
	// this module with suggestion and empty-state cells - so the cursor is
	// handed back whatever the page held.
	next := cursorAt(entries, -1)
	return newResult(lists, count, next, "", func(ctx context.Context, cur string) (*Result[*List], error) {
		return c.GetLists(ctx, count, cur)
	}), nil
}

// listSecondModule returns the cells of the second `items` list of the lists
// page, wherever it sits, like the original. The page leads with a "lists to
// follow" suggestion module; the account's own and followed lists are in the
// one after it. A page with fewer than two yields none.
func listSecondModule(entries []any) []any {
	var modules [][]any
	for _, v := range findAll(entries, "items", false) {
		if items, ok := v.([]any); ok {
			modules = append(modules, items)
		}
	}
	if len(modules) < 2 {
		return nil
	}
	return modules[1]
}

// GetList fetches a list by id. It returns ErrNotFound for a deleted or
// unknown list, and a plain error when X answers without any list at all.
func (c *Client) GetList(ctx context.Context, listID string) (*List, error) {
	resp, _, err := c.gqlGet(ctx, gqlListByRestId, vars{"listId": listID}, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	data, found := listInResponse(resp)
	if !found {
		return nil, fmt.Errorf("twitg0: invalid list id: %s", listID)
	}
	return c.listOrNotFound(data)
}

// GetListTweets retrieves the tweets of a list, newest first. A count of 0
// asks for 20. A response without a timeline - what X sends for a list that
// does not exist - is an error on every page, the first or a later one.
func (c *Client) GetListTweets(ctx context.Context, listID string, count int, cursor string) (*Result[*Tweet], error) {
	count = blcCount(count, 20)
	v := vars{"listId": listID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlListLatestTweetsTimeline, v, features, nil)
	if err != nil {
		return nil, err
	}
	entries, ok := findFirst(resp, "entries").([]any)
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid list id: %s", listID)
	}
	var tweets []*Tweet
	for _, entry := range entries {
		id := getStr(entry, "entryId")
		switch {
		case strings.HasPrefix(id, "tweet"):
			if t := tweetFromData(c, entry); t != nil {
				tweets = append(tweets, t)
			}
		case strings.HasPrefix(id, "list-conversation"):
			// A reply chain arrives as one module holding several tweets.
			content := getMap(entry, "content")
			ids := getStrSlice(content, "metadata", "conversationMetadata", "allTweetIds")
			for _, sub := range getSlice(content, "items") {
				if t := tweetFromData(c, sub); t != nil {
					t.ConversationIDs = ids
					tweets = append(tweets, t)
				}
			}
		}
	}
	// X treats count as a hint here; newResult keeps the surplus for Next.
	return newResult(tweets, count, lastCursor(entries), "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetListTweets(ctx, listID, count, cur)
	}), nil
}

// listUsers retrieves one page of the users attached to a list.
func (c *Client) listUsers(ctx context.Context, endpoint, listID string, count int, cursor string) (*Result[*User], error) {
	count = blcCount(count, 20)
	v := vars{"listId": listID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, features, nil)
	if err != nil {
		return nil, err
	}
	// X omits the bottom cursor on the last page, which ends the walk.
	var next string
	var users []*User
	for _, entry := range findFirstSlice(resp, "entries") {
		id := getStr(entry, "entryId")
		if strings.HasPrefix(id, "user") {
			// An entry X could not resolve (deleted or restricted user)
			// arrives without `result`.
			if data := blcUserResult(entry); data != nil {
				users = append(users, newUser(c, data))
			}
		} else if strings.HasPrefix(id, "cursor-bottom") {
			next = getStr(entry, "content", "value")
			break
		}
	}
	return newResult(users, count, next, "", func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.listUsers(ctx, endpoint, listID, count, cur)
	}), nil
}

// GetListMembers retrieves the members of a list; a count of 0 asks for 20.
func (c *Client) GetListMembers(ctx context.Context, listID string, count int, cursor string) (*Result[*User], error) {
	return c.listUsers(ctx, gqlListMembers, listID, count, cursor)
}

// GetListSubscribers retrieves the subscribers of a list; a count of 0 asks
// for 20.
func (c *Client) GetListSubscribers(ctx context.Context, listID string, count int, cursor string) (*Result[*User], error) {
	return c.listUsers(ctx, gqlListSubscribers, listID, count, cursor)
}

// SearchList searches lists; a count of 0 asks for 20.
func (c *Client) SearchList(ctx context.Context, query string, count int, cursor string) (*Result[*List], error) {
	count = blcCount(count, 20)
	resp, err := c.searchTimeline(ctx, query, "Lists", count, cursor)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	// The results are one module: the first page ships it whole, later
	// pages only add items to it.
	var items []any
	if cursor == "" {
		items = getSlice(entries, 0, "content", "items")
	} else {
		items = findFirstSlice(resp, "moduleItems")
	}
	var lists []*List
	for _, item := range items {
		if l := newList(c, getMap(item, "item", "itemContent", "list")); l != nil {
			lists = append(lists, l)
		}
	}
	return newResult(lists, count, lastCursor(entries), "", func(ctx context.Context, cur string) (*Result[*List], error) {
		return c.SearchList(ctx, query, count, cur)
	}), nil
}
