package bookmarks

import (
	"context"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
)

// BookmarkFolder is a bookmark collection. Collections are a Premium
// feature: on other accounts X refuses every folder call.
type BookmarkFolder struct {
	ID    string
	Name  string
	Media map[string]any // icon image data, nil when the folder has none

	// Raw is the payload the folder was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func newBookmarkFolder(c *twitg0.Client, data map[string]any) *BookmarkFolder {
	return &BookmarkFolder{
		client: c,
		Raw:    data,
		ID:     jsonx.Str(data, "id"),
		Name:   jsonx.Str(data, "name"),
		Media:  jsonx.Map(data, "media"),
	}
}

func (f *BookmarkFolder) String() string { return `<BookmarkFolder id="` + f.ID + `">` }

// GetTweets retrieves the tweets bookmarked into the folder.
func (f *BookmarkFolder) GetTweets(ctx context.Context, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return Get(ctx, f.client, count, cursor, f.ID)
}

// Edit renames the folder and returns the updated folder.
func (f *BookmarkFolder) Edit(ctx context.Context, name string) (*BookmarkFolder, error) {
	return EditFolder(ctx, f.client, f.ID, name)
}

// Delete deletes the folder.
func (f *BookmarkFolder) Delete(ctx context.Context) error {
	return DeleteFolder(ctx, f.client, f.ID)
}

// Add bookmarks a tweet into the folder.
func (f *BookmarkFolder) Add(ctx context.Context, tweetID string) error {
	return Add(ctx, f.client, tweetID, f.ID)
}

// Add adds a tweet to the bookmarks. A non-empty folderID files it
// into that bookmark folder instead.
func Add(ctx context.Context, c *twitg0.Client, tweetID, folderID string) error {
	if folderID == "" {
		return core.From(c).Mutate(ctx, api.GQLCreateBookmark, core.Vars{"tweet_id": tweetID}, nil, "failed to bookmark the tweet")
	}
	return core.From(c).Mutate(ctx, api.GQLBookmarkToFolder,
		core.Vars{"tweet_id": tweetID, "bookmark_collection_id": folderID}, nil,
		"failed to bookmark the tweet to the folder")
}

// Delete removes a tweet from the bookmarks.
func Delete(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return core.From(c).Mutate(ctx, api.GQLDeleteBookmark, core.Vars{"tweet_id": tweetID}, nil, "failed to delete the bookmark")
}

// Get retrieves the bookmarks of the authenticated account, or the
// content of one bookmark folder when folderID is not empty.
func Get(ctx context.Context, c *twitg0.Client, count int, cursor, folderID string) (*twitg0.Result[*tweets.Tweet], error) {
	v := core.Vars{"count": count, "includePromotedContent": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	endpoint := api.GQLBookmarks
	feats := core.Merge(api.Features, core.Vars{"graphql_timeline_v2_bookmark_timeline": true})
	if folderID != "" {
		v["bookmark_collection_id"] = folderID
		endpoint, feats = api.GQLBookmarkFolderTimeline, api.BookmarkFolderTimelineFeatures
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, feats, nil)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	if len(entries) == 0 {
		return core.EmptyResult[*tweets.Tweet](), nil
	}
	var tweetsList []*tweets.Tweet
	for _, entry := range entries {
		if t := tweets.FromData(c, entry); t != nil {
			tweetsList = append(tweetsList, t)
		}
	}
	// A folder timeline can only be walked forwards.
	prev := ""
	if folderID == "" {
		prev = jsonx.CursorAt(entries, -2)
	}
	return core.NewResult(tweetsList, count, jsonx.LastCursor(entries), prev, func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return Get(ctx, c, count, cur, folderID)
	}), nil
}

// DeleteAll removes every bookmark of the authenticated account.
func DeleteAll(ctx context.Context, c *twitg0.Client) error {
	return core.From(c).Mutate(ctx, api.GQLBookmarksAllDelete, core.Vars{}, nil, "failed to delete the bookmarks")
}

// GetFolders retrieves the bookmark folders of the authenticated
// account.
func GetFolders(ctx context.Context, c *twitg0.Client, cursor string) (*twitg0.Result[*BookmarkFolder], error) {
	v := core.Vars{}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLBookmarkFoldersSlice, v, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := core.FatalBodyError(resp, "bookmark_collections_slice", "failed to retrieve the bookmark folders"); err != nil {
		return nil, err
	}
	slice := jsonx.FindFirstMap(resp, "bookmark_collections_slice")
	var folders []*BookmarkFolder
	for _, item := range jsonx.Slice(slice, "items") {
		if m, ok := item.(map[string]any); ok {
			folders = append(folders, newBookmarkFolder(c, m))
		}
	}
	// X leaves next_cursor out on the last page, which ends the walk.
	next := jsonx.Str(slice, "slice_info", "next_cursor")
	return core.NewResult(folders, 0, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*BookmarkFolder], error) {
		return GetFolders(ctx, c, cur)
	}), nil
}

// EditFolder renames a bookmark folder and returns the updated
// folder.
func EditFolder(ctx context.Context, c *twitg0.Client, folderID, name string) (*BookmarkFolder, error) {
	return bookmarkFolderMutation(ctx, c, api.GQLEditBookmarkFolder,
		core.Vars{"bookmark_collection_id": folderID, "name": name}, "bookmark_collection_update")
}

// DeleteFolder deletes a bookmark folder.
func DeleteFolder(ctx context.Context, c *twitg0.Client, folderID string) error {
	return core.From(c).Mutate(ctx, api.GQLDeleteBookmarkFolder, core.Vars{"bookmark_collection_id": folderID}, nil,
		"failed to delete the bookmark folder")
}

// CreateFolder creates a bookmark folder.
func CreateFolder(ctx context.Context, c *twitg0.Client, name string) (*BookmarkFolder, error) {
	return bookmarkFolderMutation(ctx, c, api.GQLCreateBookmarkFolder, core.Vars{"name": name}, "bookmark_collection_create")
}

// bookmarkFolderMutation sends a folder mutation and builds the folder X
// answers with under data[key].
func bookmarkFolderMutation(ctx context.Context, c *twitg0.Client, endpoint string, v core.Vars, key string) (*BookmarkFolder, error) {
	resp, _, err := core.From(c).GQLPost(ctx, endpoint, v, nil, nil)
	if err != nil {
		return nil, err
	}
	folder := jsonx.Map(resp, "data", key)
	if folder == nil {
		// Bookmark collections are Premium-only: other accounts get code 37,
		// "User is not authorized to use bookmark collections", and no data.
		return nil, core.MissingError(resp, twitg0.ErrTwitter, "X returned no bookmark folder")
	}
	return newBookmarkFolder(c, folder), nil
}

// --- helpers shared by the bookmarks / lists / communities family ("blc") ---
