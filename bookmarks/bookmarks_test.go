package bookmarks

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/tweets"
)

// --- fixtures shared by the bookmarks / lists / communities tests ---

func blcTweetIDs(tweetsList []*tweets.Tweet) string {
	ids := make([]string, len(tweetsList))
	for i, t := range tweetsList {
		ids[i] = t.ID
	}
	return strings.Join(ids, ",")
}

// --- bookmarks ---

func TestBookmarkMutations(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("POST https://x.com/i/api/graphql/", `{"data":{"done":"Done"}}`)

	steps := []struct {
		name     string
		do       func() error
		endpoint string
		vars     string
	}{
		{"bookmark", func() error { return Add(ctx, c, "1", "") }, "/CreateBookmark", `{"tweet_id":"1"}`},
		{"bookmark to folder", func() error { return Add(ctx, c, "1", "f1") }, "/bookmarkTweetToFolder",
			`{"tweet_id":"1","bookmark_collection_id":"f1"}`},
		{"delete", func() error { return Delete(ctx, c, "1") }, "/DeleteBookmark", `{"tweet_id":"1"}`},
		{"delete all", func() error { return DeleteAll(ctx, c) }, "/BookmarksAllDelete", `{}`},
		{"delete folder", func() error { return DeleteFolder(ctx, c, "f1") }, "/DeleteBookmarkFolder",
			`{"bookmark_collection_id":"f1"}`},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		call := fx.Calls()[len(fx.Calls())-1]
		if !strings.HasSuffix(call.URL, s.endpoint) {
			t.Errorf("%s: sent to %s", s.name, call.URL)
		}
		fakex.BlcWantVars(t, call, s.vars)
	}

	// "Already bookmarked" arrives with status 200 and an errors array;
	// like twifork, that is not reported as a failure.
	fx.On("/CreateBookmark", `{"errors":[{"message":"You have already bookmarked this Tweet","code":405}],"data":{}}`)
	if err := Add(ctx, c, "1", ""); err != nil {
		t.Fatalf("a 200 answer must be a success, got %v", err)
	}
	// A failed request still is.
	fx.OnStatus("/CreateBookmark", 403, `{"errors":[{"message":"nope","code":37}]}`)
	if err := Add(ctx, c, "1", ""); !errors.Is(err, twitg0.ErrForbidden) {
		t.Fatalf("want ErrForbidden, got %v", err)
	}
	// Errors next to usable data are not a failure.
	fx.On("/CreateBookmark", `{"errors":[{"message":"partial"}],"data":{"tweet_bookmark_put":"Done"}}`)
	if err := Add(ctx, c, "1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestGetBookmarks(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/Bookmarks?", fakex.BlcTimeline(
		fakex.BlcTweetEntry("tweet-1", "1"), fakex.BlcTweetEntry("tweet-2", "2"), fakex.BlcTweetEntry("tweet-3", "3"),
		`{"entryId":"tweet-4","content":{"itemContent":{"tweet_results":{"result":{"__typename":"TweetTombstone"}}}}}`,
		fakex.BlcCursorEntry("cursor-top-0", "TOP"), fakex.BlcCursorEntry("cursor-bottom-0", "BOT")))

	page, err := Get(ctx, c, "", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,2" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("page = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	call := fx.Last("/Bookmarks?")
	fakex.BlcWantVars(t, call, `{"count":2,"includePromotedContent":true}`)
	if !strings.Contains(call.Query["features"], `"graphql_timeline_v2_bookmark_timeline":true`) {
		t.Errorf("features = %s", call.Query["features"])
	}

	// The surplus is served before another request goes out.
	if page, err = page.Next(ctx); err != nil || blcTweetIDs(page.Items) != "3" || fx.Count("/Bookmarks?") != 1 {
		t.Fatalf("overflow page = %v err=%v requests=%d", page.Items, err, fx.Count("/Bookmarks?"))
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/Bookmarks?"), `{"count":2,"includePromotedContent":true,"cursor":"BOT"}`)

	// No count asks for 20.
	if page, err = Get(ctx, c, "", 0, ""); err != nil || blcTweetIDs(page.Items) != "1,2,3" {
		t.Fatalf("default page = %v err=%v", page, err)
	}
	fakex.BlcWantVars(t, fx.Last("/Bookmarks?"), `{"count":20,"includePromotedContent":true}`)

	fx.On("/Bookmarks?", `{"data":{}}`)
	if page, err = Get(ctx, c, "", 2, ""); err != nil || page.Len() != 0 {
		t.Fatalf("empty: %v %v", page, err)
	}
}

func TestGetBookmarksFolder(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/BookmarkFolderTimeline?", fakex.BlcTimeline(
		fakex.BlcTweetEntry("tweet-1", "1"), fakex.BlcCursorEntry("cursor-top-0", "TOP"), fakex.BlcCursorEntry("cursor-bottom-0", "BOT")))

	folder := newBookmarkFolder(c, map[string]any{"id": "f1", "name": "Go"})
	page, err := folder.GetTweets(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1" || page.NextCursor != "BOT" || page.PreviousCursor != "" {
		t.Fatalf("page = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	call := fx.Last("/BookmarkFolderTimeline?")
	fakex.BlcWantVars(t, call, `{"count":20,"includePromotedContent":true,"bookmark_collection_id":"f1","cursor":"BOT"}`)
	if strings.Contains(call.Query["features"], "graphql_timeline_v2_bookmark_timeline") {
		t.Errorf("folder timeline sent the bookmarks features")
	}
}

func TestBookmarkFolders(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.OnFunc("/BookmarkFoldersSlice?", func(call fakex.Call) (int, string) {
		if strings.Contains(call.Query["variables"], "CUR") {
			return 200, `{"data":{"viewer":{"user_results":{"result":{"bookmark_collections_slice":{
			 "items":[{"id":"f3","name":"Three","media":null}],"slice_info":{}}}}}}}`
		}
		return 200, `{"data":{"viewer":{"user_results":{"result":{"bookmark_collections_slice":{
		 "items":[{"id":"f1","name":"One","media":{"media_key":"k"}},{"id":"f2","name":"Two"}],
		 "slice_info":{"next_cursor":"CUR"}}}}}}}`
	})
	page, err := GetFolders(ctx, c, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].ID != "f1" || page.Items[0].Name != "One" ||
		page.Items[0].Media["media_key"] != "k" || page.Items[1].Media != nil || page.NextCursor != "CUR" {
		t.Fatalf("folders = %v next=%q", page.Items, page.NextCursor)
	}
	fakex.BlcWantVars(t, fx.Last("/BookmarkFoldersSlice?"), `{}`)
	if page, err = page.Next(ctx); err != nil || page.Len() != 1 || page.Items[0].ID != "f3" || page.NextCursor != "" {
		t.Fatalf("second page = %v err=%v", page, err)
	}
	fakex.BlcWantVars(t, fx.Last("/BookmarkFoldersSlice?"), `{"cursor":"CUR"}`)
	// The last page has no cursor: the walk ends without a request.
	if page, err = page.Next(ctx); err != nil || page.Len() != 0 || fx.Count("/BookmarkFoldersSlice?") != 2 {
		t.Fatalf("after the last page: %v err=%v", page, err)
	}

	fx.On("/BookmarkFoldersSlice?", `{"errors":[{"message":"boom"}],"data":{"viewer":{}}}`)
	if _, err = GetFolders(ctx, c, ""); !errors.Is(err, twitg0.ErrTwitter) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want the body error, got %v", err)
	}
}

func TestBookmarkFolderMutations(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()

	fx.On("/createBookmarkFolder", `{"data":{"bookmark_collection_create":{"id":"f1","name":"Go","media":null}}}`)
	folder, err := CreateFolder(ctx, c, "Go")
	if err != nil || folder.ID != "f1" || folder.Name != "Go" || folder.String() != `<BookmarkFolder id="f1">` {
		t.Fatalf("created %v err=%v", folder, err)
	}
	fakex.BlcWantVars(t, fx.Last("/createBookmarkFolder"), `{"name":"Go"}`)

	fx.On("/EditBookmarkFolder", `{"data":{"bookmark_collection_update":{"id":"f1","name":"Golang"}}}`)
	if folder, err = folder.Edit(ctx, "Golang"); err != nil || folder.Name != "Golang" {
		t.Fatalf("edited %v err=%v", folder, err)
	}
	fakex.BlcWantVars(t, fx.Last("/EditBookmarkFolder"), `{"bookmark_collection_id":"f1","name":"Golang"}`)

	fx.On("POST https://x.com/i/api/graphql/", `{"data":{"done":"Done"}}`)
	if err = folder.Add(ctx, "7"); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/bookmarkTweetToFolder"), `{"tweet_id":"7","bookmark_collection_id":"f1"}`)
	if err = folder.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	fakex.BlcWantVars(t, fx.Last("/DeleteBookmarkFolder"), `{"bookmark_collection_id":"f1"}`)

	// Folders are Premium-only; everyone else gets code 37 and no data.
	fx.On("/createBookmarkFolder", `{"errors":[{"message":"User is not authorized to use bookmark collections","code":37}]}`)
	_, err = CreateFolder(ctx, c, "Go")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 37 || !strings.Contains(apiErr.Message, "not authorized") {
		t.Fatalf("want code 37, got %v", err)
	}
	fx.On("/createBookmarkFolder", `{"data":{}}`)
	if _, err = CreateFolder(ctx, c, "Go"); !errors.Is(err, twitg0.ErrTwitter) {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
	fx.On("/createBookmarkFolder", `{"errors":[{"message":"partial"}],"data":{"bookmark_collection_create":null}}`)
	if _, err = CreateFolder(ctx, c, "Go"); !errors.Is(err, twitg0.ErrTwitter) || !strings.Contains(err.Error(), "no folder") {
		t.Fatalf("want the missing folder error, got %v", err)
	}
	// A refused edit has no folder to build either.
	fx.On("/EditBookmarkFolder", `{"errors":[{"message":"User is not authorized to use bookmark collections","code":37}]}`)
	if _, err = EditFolder(ctx, c, "f1", "x"); !errors.As(err, &apiErr) || apiErr.Code != 37 {
		t.Fatalf("want code 37, got %v", err)
	}
}
