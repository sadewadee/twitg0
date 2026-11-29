package twitg0

import "context"

// BookmarkFolder is a bookmark collection. Collections are a Premium
// feature: on other accounts X refuses every folder call.
type BookmarkFolder struct {
	ID    string
	Name  string
	Media map[string]any // icon image data, nil when the folder has none

	// Raw is the payload the folder was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newBookmarkFolder(c *Client, data map[string]any) *BookmarkFolder {
	return &BookmarkFolder{
		client: c,
		Raw:    data,
		ID:     getStr(data, "id"),
		Name:   getStr(data, "name"),
		Media:  getMap(data, "media"),
	}
}

func (f *BookmarkFolder) String() string { return `<BookmarkFolder id="` + f.ID + `">` }

// GetTweets retrieves the tweets bookmarked into the folder, 20 per page
// like the Python original, which offers no count here.
func (f *BookmarkFolder) GetTweets(ctx context.Context, cursor string) (*Result[*Tweet], error) {
	return f.client.GetBookmarks(ctx, f.ID, 20, cursor)
}

// Edit renames the folder and returns the updated folder.
func (f *BookmarkFolder) Edit(ctx context.Context, name string) (*BookmarkFolder, error) {
	return f.client.EditBookmarkFolder(ctx, f.ID, name)
}

// Delete deletes the folder.
func (f *BookmarkFolder) Delete(ctx context.Context) error {
	return f.client.DeleteBookmarkFolder(ctx, f.ID)
}

// Add bookmarks a tweet into the folder.
func (f *BookmarkFolder) Add(ctx context.Context, tweetID string) error {
	return f.client.BookmarkTweet(ctx, tweetID, f.ID)
}

// BookmarkTweet adds a tweet to the bookmarks. A non-empty folderID files it
// into that bookmark folder instead.
//
// Only a failed request is an error: X answers 200 with an `errors` array
// for a tweet that is already bookmarked, and that reads as success.
func (c *Client) BookmarkTweet(ctx context.Context, tweetID, folderID string) error {
	if folderID == "" {
		return c.blcPost(ctx, gqlCreateBookmark, vars{"tweet_id": tweetID}, nil)
	}
	return c.blcPost(ctx, gqlBookmarkToFolder, vars{"tweet_id": tweetID, "bookmark_collection_id": folderID}, nil)
}

// DeleteBookmark removes a tweet from the bookmarks. Like BookmarkTweet it
// fails only with the request.
func (c *Client) DeleteBookmark(ctx context.Context, tweetID string) error {
	return c.blcPost(ctx, gqlDeleteBookmark, vars{"tweet_id": tweetID}, nil)
}

// GetBookmarks retrieves the bookmarks of the authenticated account, or the
// content of one bookmark folder when folderID is not empty. A count of 0
// asks for 20.
func (c *Client) GetBookmarks(ctx context.Context, folderID string, count int, cursor string) (*Result[*Tweet], error) {
	count = blcCount(count, 20)
	v := vars{"count": count, "includePromotedContent": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	endpoint := gqlBookmarks
	feats := merge(features, vars{"graphql_timeline_v2_bookmark_timeline": true})
	if folderID != "" {
		v["bookmark_collection_id"] = folderID
		endpoint, feats = gqlBookmarkFolderTimeline, bookmarkFolderTimelineFeatures
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, feats, nil)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	if len(entries) == 0 {
		return emptyResult[*Tweet](), nil
	}
	var tweets []*Tweet
	for _, entry := range entries {
		if t := tweetFromData(c, entry); t != nil {
			tweets = append(tweets, t)
		}
	}
	// A folder timeline can only be walked forwards.
	prev := ""
	if folderID == "" {
		prev = cursorAt(entries, -2)
	}
	// X treats count as a hint here; newResult keeps the surplus for Next.
	return newResult(tweets, count, lastCursor(entries), prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetBookmarks(ctx, folderID, count, cur)
	}), nil
}

// DeleteAllBookmarks removes every bookmark of the authenticated account.
// Only a failed request is an error.
func (c *Client) DeleteAllBookmarks(ctx context.Context) error {
	return c.blcPost(ctx, gqlBookmarksAllDelete, vars{}, nil)
}

// GetBookmarkFolders retrieves the bookmark folders of the authenticated
// account.
func (c *Client) GetBookmarkFolders(ctx context.Context, cursor string) (*Result[*BookmarkFolder], error) {
	v := vars{}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlBookmarkFoldersSlice, v, nil, nil)
	if err != nil {
		return nil, err
	}
	// A refusal (code 37, "User is not authorized to use bookmark
	// collections") comes back with a viewer shell in `data`, which would
	// otherwise read as "no folders".
	if err := fatalBodyError(resp, "bookmark_collections_slice", "failed to retrieve the bookmark folders"); err != nil {
		return nil, err
	}
	slice := findFirstMap(resp, "bookmark_collections_slice")
	var folders []*BookmarkFolder
	for _, item := range getSlice(slice, "items") {
		if m, ok := item.(map[string]any); ok {
			folders = append(folders, newBookmarkFolder(c, m))
		}
	}
	// X leaves next_cursor out on the last page, which ends the walk.
	next := getStr(slice, "slice_info", "next_cursor")
	return newResult(folders, 0, next, "", c.GetBookmarkFolders), nil
}

// EditBookmarkFolder renames a bookmark folder and returns the updated
// folder.
func (c *Client) EditBookmarkFolder(ctx context.Context, folderID, name string) (*BookmarkFolder, error) {
	resp, _, err := c.gqlPost(ctx, gqlEditBookmarkFolder, vars{"bookmark_collection_id": folderID, "name": name}, nil, nil)
	if err != nil {
		return nil, err
	}
	folder := getMap(resp, "data", "bookmark_collection_update")
	if folder == nil {
		return nil, blcMissing(resp, ErrTwitter, "X returned no bookmark folder")
	}
	return newBookmarkFolder(c, folder), nil
}

// DeleteBookmarkFolder deletes a bookmark folder. Only a failed request is
// an error.
func (c *Client) DeleteBookmarkFolder(ctx context.Context, folderID string) error {
	return c.blcPost(ctx, gqlDeleteBookmarkFolder, vars{"bookmark_collection_id": folderID}, nil)
}

// CreateBookmarkFolder creates a bookmark folder.
func (c *Client) CreateBookmarkFolder(ctx context.Context, name string) (*BookmarkFolder, error) {
	resp, _, err := c.gqlPost(ctx, gqlCreateBookmarkFolder, vars{"name": name}, nil, nil)
	if err != nil {
		return nil, err
	}
	// Bookmark collections are Premium-only: other accounts get code 37,
	// "User is not authorized to use bookmark collections", and no folder.
	if err := fatalBodyError(resp, "bookmark_collection_create", "failed to create the bookmark folder"); err != nil {
		return nil, err
	}
	folder := getMap(resp, "data", "bookmark_collection_create")
	if folder == nil {
		return nil, newErr(ErrTwitter, "X returned no folder for the new bookmark collection")
	}
	return newBookmarkFolder(c, folder), nil
}

// --- helpers shared by the bookmarks / lists / communities / relations files ("blc") ---

// blcCount applies a default page size: a count that was not given (<= 0)
// becomes def.
func blcCount(count, def int) int {
	if count <= 0 {
		return def
	}
	return count
}

// blcPost sends a GraphQL mutation whose answer carries nothing worth
// returning. Only the request itself can fail: a 200 answer is success even
// when the body has an `errors` array ("already bookmarked", a banner that
// is already gone).
func (c *Client) blcPost(ctx context.Context, endpoint string, v, feats vars) error {
	_, _, err := c.gqlPost(ctx, endpoint, v, feats, nil)
	return err
}

// blcMissing is the error for a response that lacks the object the call is
// meant to return: X's explanation when it sent one, kind with msg
// otherwise.
func blcMissing(resp any, kind error, msg string) error {
	if errs := getSlice(resp, "errors"); len(errs) > 0 {
		return bodyError(errs, ErrTwitter, msg)
	}
	return newErr(kind, "%s", msg)
}

// blcUserResultPaths are the places a user result sits in, relative to a
// timeline entry, a module item or an itemContent.
var blcUserResultPaths = [][]any{
	{"content", "itemContent", "user_results", "result"},
	{"item", "itemContent", "user_results", "result"},
	{"itemContent", "user_results", "result"},
	{"user_results", "result"},
}

// blcUserResult returns the user result an entry carries, or nil.
//
// The known paths are tried before a generic search: Go maps lose JSON key
// order, and a promoted account also carries
// promotedMetadata.advertiser_results.result, which a sorted-key search
// reaches before user_results.
func blcUserResult(entry any) map[string]any {
	for _, path := range blcUserResultPaths {
		if r := getMap(entry, path...); r != nil {
			return r
		}
	}
	return findFirstMap(entry, "result")
}
