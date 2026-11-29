package twitg0

import (
	"context"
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
func (l *List) Edit(ctx context.Context, opts EditListOptions) (*List, error) {
	return l.client.EditList(ctx, l.ID, opts)
}

// AddMember adds a user to the list and returns the updated list.
func (l *List) AddMember(ctx context.Context, userID string) (*List, error) {
	return l.client.AddListMember(ctx, l.ID, userID)
}

// RemoveMember removes a user from the list and returns the updated list.
func (l *List) RemoveMember(ctx context.Context, userID string) (*List, error) {
	return l.client.RemoveListMember(ctx, l.ID, userID)
}

// GetTweets retrieves the tweets of the list.
func (l *List) GetTweets(ctx context.Context, count int, cursor string) (*Result[*Tweet], error) {
	return l.client.GetListTweets(ctx, l.ID, count, cursor)
}

// GetMembers retrieves the members of the list.
func (l *List) GetMembers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	return l.client.GetListMembers(ctx, l.ID, count, cursor)
}

// GetSubscribers retrieves the subscribers of the list.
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

// listFromResponse builds the list a response carries under `list`.
func (c *Client) listFromResponse(resp any) (*List, error) {
	if l := newList(c, findFirstMap(resp, "list")); l != nil {
		return l, nil
	}
	return nil, blcMissing(resp, ErrNotFound, "the list does not exist")
}

// CreateList creates a list.
func (c *Client) CreateList(ctx context.Context, name, description string, isPrivate bool) (*List, error) {
	resp, _, err := c.gqlPost(ctx, gqlCreateList,
		vars{"isPrivate": isPrivate, "name": name, "description": description}, createListFeatures, nil)
	if err != nil {
		return nil, err
	}
	return c.listFromResponse(resp)
}

// DeleteList deletes a list.
func (c *Client) DeleteList(ctx context.Context, listID string) error {
	return c.blcMutate(ctx, gqlDeleteList, vars{"listId": listID}, createListFeatures, "failed to delete the list")
}

// EditListBanner sets the banner image of a list to an uploaded media.
func (c *Client) EditListBanner(ctx context.Context, listID, mediaID string) error {
	return c.blcMutate(ctx, gqlEditListBanner, vars{"listId": listID, "mediaId": mediaID}, listFeatures,
		"failed to edit the list banner")
}

// DeleteListBanner removes the custom banner of a list.
func (c *Client) DeleteListBanner(ctx context.Context, listID string) error {
	return c.blcMutate(ctx, gqlDeleteListBanner, vars{"listId": listID}, listFeatures,
		"failed to delete the list banner")
}

// EditListOptions selects what EditList changes; zero fields are left as
// they are.
type EditListOptions struct {
	Name        string  // new name, "" keeps the current one
	Description *string // new description, nil keeps the current one
	IsPrivate   *bool   // true makes the list private, false public, nil keeps it
}

// EditList changes the name, description or visibility of a list and returns
// the updated list.
func (c *Client) EditList(ctx context.Context, listID string, opts EditListOptions) (*List, error) {
	v := vars{"listId": listID}
	if opts.Name != "" {
		v["name"] = opts.Name
	}
	if opts.Description != nil {
		v["description"] = *opts.Description
	}
	if opts.IsPrivate != nil {
		v["isPrivate"] = *opts.IsPrivate
	}
	resp, _, err := c.gqlPost(ctx, gqlUpdateList, v, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	return c.listFromResponse(resp)
}

// AddListMember adds a user to a list and returns the updated list.
func (c *Client) AddListMember(ctx context.Context, listID, userID string) (*List, error) {
	return c.listMemberMutation(ctx, gqlListAddMember, listID, userID)
}

// RemoveListMember removes a user from a list and returns the updated list.
func (c *Client) RemoveListMember(ctx context.Context, listID, userID string) (*List, error) {
	return c.listMemberMutation(ctx, gqlListRemoveMember, listID, userID)
}

func (c *Client) listMemberMutation(ctx context.Context, endpoint, listID, userID string) (*List, error) {
	resp, _, err := c.gqlPost(ctx, endpoint, vars{"listId": listID, "userId": userID}, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	return c.listFromResponse(resp)
}

// GetLists retrieves the lists the authenticated account owns or follows.
func (c *Client) GetLists(ctx context.Context, count int, cursor string) (*Result[*List], error) {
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
	for _, item := range listOwnedModuleItems(entries) {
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

// listOwnedModuleItems returns the cells of the module that holds the
// account's own and followed lists. The page leads with a "lists to follow"
// suggestion module, so it is the second module of the timeline; the entry
// id is checked first so that a page without suggestions still works.
func listOwnedModuleItems(entries []any) []any {
	var modules [][]any
	for i := range entries {
		items := getSlice(entries, i, "content", "items")
		if items == nil {
			continue
		}
		if strings.HasPrefix(getStr(entries, i, "entryId"), "owned-subscribed-list-module") {
			return items
		}
		modules = append(modules, items)
	}
	if len(modules) >= 2 {
		return modules[1]
	}
	return nil
}

// GetList fetches a list by id.
func (c *Client) GetList(ctx context.Context, listID string) (*List, error) {
	resp, _, err := c.gqlGet(ctx, gqlListByRestId, vars{"listId": listID}, listFeatures, nil)
	if err != nil {
		return nil, err
	}
	return c.listFromResponse(resp)
}

// listConversationIDs returns every tweet id of a conversation module, when
// X ships them.
func listConversationIDs(content map[string]any) []string {
	return getStrSlice(content, "metadata", "conversationMetadata", "allTweetIds")
}

// GetListTweets retrieves the tweets of a list, newest first.
func (c *Client) GetListTweets(ctx context.Context, listID string, count int, cursor string) (*Result[*Tweet], error) {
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
		if cursor != "" {
			return emptyResult[*Tweet](), nil
		}
		return nil, blcMissing(resp, ErrNotFound, "invalid list id: "+listID)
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
			ids := listConversationIDs(content)
			for _, sub := range getSlice(content, "items") {
				if t := tweetFromData(c, sub); t != nil {
					t.ConversationIDs = ids
					tweets = append(tweets, t)
				}
			}
		}
	}
	return newResult(tweets, count, lastCursor(entries), "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetListTweets(ctx, listID, count, cur)
	}), nil
}

// listUsers retrieves one page of the users attached to a list.
func (c *Client) listUsers(ctx context.Context, endpoint, listID string, count int, cursor string) (*Result[*User], error) {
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
		if strings.HasPrefix(id, "cursor-bottom") {
			next = getStr(entry, "content", "value")
			break
		}
		if !strings.HasPrefix(id, "user") {
			continue
		}
		// An entry X could not resolve (deleted or restricted user)
		// arrives without `result`.
		if data := findFirstMap(entry, "result"); data != nil {
			users = append(users, newUser(c, data))
		}
	}
	return newResult(users, count, next, "", func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.listUsers(ctx, endpoint, listID, count, cur)
	}), nil
}

// GetListMembers retrieves the members of a list.
func (c *Client) GetListMembers(ctx context.Context, listID string, count int, cursor string) (*Result[*User], error) {
	return c.listUsers(ctx, gqlListMembers, listID, count, cursor)
}

// GetListSubscribers retrieves the subscribers of a list.
func (c *Client) GetListSubscribers(ctx context.Context, listID string, count int, cursor string) (*Result[*User], error) {
	return c.listUsers(ctx, gqlListSubscribers, listID, count, cursor)
}

// SearchList searches lists.
func (c *Client) SearchList(ctx context.Context, query string, count int, cursor string) (*Result[*List], error) {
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
