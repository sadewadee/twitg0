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

// GetTweets retrieves the tweets bookmarked into the folder.
func (f *BookmarkFolder) GetTweets(ctx context.Context, count int, cursor string) (*Result[*Tweet], error) {
	return f.client.GetBookmarks(ctx, count, cursor, f.ID)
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
func (c *Client) BookmarkTweet(ctx context.Context, tweetID, folderID string) error {
	if folderID == "" {
		return c.blcMutate(ctx, gqlCreateBookmark, vars{"tweet_id": tweetID}, nil, "failed to bookmark the tweet")
	}
	return c.blcMutate(ctx, gqlBookmarkToFolder,
		vars{"tweet_id": tweetID, "bookmark_collection_id": folderID}, nil,
		"failed to bookmark the tweet to the folder")
}

// DeleteBookmark removes a tweet from the bookmarks.
func (c *Client) DeleteBookmark(ctx context.Context, tweetID string) error {
	return c.blcMutate(ctx, gqlDeleteBookmark, vars{"tweet_id": tweetID}, nil, "failed to delete the bookmark")
}

// GetBookmarks retrieves the bookmarks of the authenticated account, or the
// content of one bookmark folder when folderID is not empty.
func (c *Client) GetBookmarks(ctx context.Context, count int, cursor, folderID string) (*Result[*Tweet], error) {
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
	return newResult(tweets, count, lastCursor(entries), prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetBookmarks(ctx, count, cur, folderID)
	}), nil
}

// DeleteAllBookmarks removes every bookmark of the authenticated account.
func (c *Client) DeleteAllBookmarks(ctx context.Context) error {
	return c.blcMutate(ctx, gqlBookmarksAllDelete, vars{}, nil, "failed to delete the bookmarks")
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
	if err := blcFatalError(resp, "bookmark_collections_slice", "failed to retrieve the bookmark folders"); err != nil {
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
	return c.bookmarkFolderMutation(ctx, gqlEditBookmarkFolder,
		vars{"bookmark_collection_id": folderID, "name": name}, "bookmark_collection_update")
}

// DeleteBookmarkFolder deletes a bookmark folder.
func (c *Client) DeleteBookmarkFolder(ctx context.Context, folderID string) error {
	return c.blcMutate(ctx, gqlDeleteBookmarkFolder, vars{"bookmark_collection_id": folderID}, nil,
		"failed to delete the bookmark folder")
}

// CreateBookmarkFolder creates a bookmark folder.
func (c *Client) CreateBookmarkFolder(ctx context.Context, name string) (*BookmarkFolder, error) {
	return c.bookmarkFolderMutation(ctx, gqlCreateBookmarkFolder, vars{"name": name}, "bookmark_collection_create")
}

// bookmarkFolderMutation sends a folder mutation and builds the folder X
// answers with under data[key].
func (c *Client) bookmarkFolderMutation(ctx context.Context, endpoint string, v vars, key string) (*BookmarkFolder, error) {
	resp, _, err := c.gqlPost(ctx, endpoint, v, nil, nil)
	if err != nil {
		return nil, err
	}
	folder := getMap(resp, "data", key)
	if folder == nil {
		// Bookmark collections are Premium-only: other accounts get code 37,
		// "User is not authorized to use bookmark collections", and no data.
		return nil, blcMissing(resp, ErrTwitter, "X returned no bookmark folder")
	}
	return newBookmarkFolder(c, folder), nil
}

// --- helpers shared by the bookmarks / lists / communities family ("blc") ---

// blcBodyError turns the `errors` array of a GraphQL body into an error: a
// typed one when X sent a code the client knows, ErrTwitter with X's own
// message (or fallback) otherwise.
func blcBodyError(errs []any, fallback string) error {
	if err := errorFromBody(errs); err != nil {
		return err
	}
	code := int(getInt(errs, 0, "code"))
	if code == 0 {
		code = int(getInt(errs, 0, "extensions", "code"))
	}
	return &APIError{Kind: ErrTwitter, Code: code, Message: firstNonEmpty(getStr(errs, 0, "message"), fallback)}
}

// blcFatalError is the error for a response whose GraphQL errors left
// nothing usable behind (see fatalErrors), or nil.
func blcFatalError(resp any, required, fallback string) error {
	if errs := fatalErrors(resp, required); len(errs) > 0 {
		return blcBodyError(errs, fallback)
	}
	return nil
}

// blcMissing is the error for a response without the object that was asked
// for: X's explanation when it sent one, kind with msg otherwise.
func blcMissing(resp any, kind error, msg string) error {
	if errs := getSlice(resp, "errors"); len(errs) > 0 {
		return blcBodyError(errs, msg)
	}
	return newErr(kind, "%s", msg)
}

// blcMutate sends a GraphQL mutation whose answer carries nothing worth
// returning. X can report a refusal with status 200 and an `errors` array
// next to empty data or a null result; those must not read as success.
// Errors next to a result are a nested field failing, not the mutation.
func (c *Client) blcMutate(ctx context.Context, endpoint string, v, feats vars, fallback string) error {
	resp, _, err := c.gqlPost(ctx, endpoint, v, feats, nil)
	if err != nil {
		return err
	}
	errs := getSlice(resp, "errors")
	if len(errs) == 0 {
		return nil
	}
	for _, result := range getMap(resp, "data") {
		if result != nil {
			return nil
		}
	}
	return blcBodyError(errs, fallback)
}
