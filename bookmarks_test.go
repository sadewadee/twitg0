package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// --- fixtures shared by the bookmarks / lists / communities tests ---

// blcTweetResult is a minimal tweet result; extra is spliced in as further
// members (start it with a comma).
func blcTweetResult(id, extra string) string {
	return `{"__typename":"Tweet","rest_id":"` + id + `",
	 "core":{"user_results":{"result":{"rest_id":"9","core":{"screen_name":"gopher"}}}},
	 "legacy":{"full_text":"tweet ` + id + `"}` + extra + `}`
}

func blcTweetEntry(entryID, id string) string {
	return `{"entryId":"` + entryID + `","content":{"itemContent":{"tweet_results":{"result":` + blcTweetResult(id, "") + `}}}}`
}

func blcCursorEntry(entryID, value string) string {
	return `{"entryId":"` + entryID + `","content":{"value":"` + value + `"}}`
}

// blcTimeline wraps entries into a timeline response.
func blcTimeline(entries ...string) string {
	return `{"data":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[` +
		strings.Join(entries, ",") + `]}]}}}`
}

// blcWantVars asserts the GraphQL variables of a call: the query parameter
// of a GET, the body member of a POST.
func blcWantVars(t *testing.T, call fakeCall, want string) {
	t.Helper()
	raw := call.Query["variables"]
	if call.Method == "POST" {
		var body struct {
			Variables json.RawMessage `json:"variables"`
			QueryID   string          `json:"queryId"`
		}
		if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
			t.Fatalf("bad body %q: %v", call.Body, err)
		}
		if body.QueryID == "" || !strings.Contains(call.URL, "/"+body.QueryID+"/") {
			t.Errorf("queryId %q does not match %s", body.QueryID, call.URL)
		}
		raw = string(body.Variables)
	}
	var got, exp any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("bad variables %q: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(want), &exp); err != nil {
		t.Fatalf("bad expectation %q: %v", want, err)
	}
	if !reflect.DeepEqual(got, exp) {
		url, _, _ := strings.Cut(call.URL, "?")
		t.Errorf("%s %s\nvariables = %s\n     want = %s", call.Method, url, raw, want)
	}
}

func blcTweetIDs(tweets []*Tweet) string {
	ids := make([]string, len(tweets))
	for i, t := range tweets {
		ids[i] = t.ID
	}
	return strings.Join(ids, ",")
}

// --- bookmarks ---

func TestBookmarkMutations(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("POST https://x.com/i/api/graphql/", `{"data":{"done":"Done"}}`)

	steps := []struct {
		name     string
		do       func() error
		endpoint string
		vars     string
	}{
		{"bookmark", func() error { return c.BookmarkTweet(ctx, "1", "") }, "/CreateBookmark", `{"tweet_id":"1"}`},
		{"bookmark to folder", func() error { return c.BookmarkTweet(ctx, "1", "f1") }, "/bookmarkTweetToFolder",
			`{"tweet_id":"1","bookmark_collection_id":"f1"}`},
		{"delete", func() error { return c.DeleteBookmark(ctx, "1") }, "/DeleteBookmark", `{"tweet_id":"1"}`},
		{"delete all", func() error { return c.DeleteAllBookmarks(ctx) }, "/BookmarksAllDelete", `{}`},
		{"delete folder", func() error { return c.DeleteBookmarkFolder(ctx, "f1") }, "/DeleteBookmarkFolder",
			`{"bookmark_collection_id":"f1"}`},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		call := fx.calls[len(fx.calls)-1]
		if !strings.HasSuffix(call.URL, s.endpoint) {
			t.Errorf("%s: sent to %s", s.name, call.URL)
		}
		blcWantVars(t, call, s.vars)
	}

	// A 200 answer is success whatever the body says: "already bookmarked"
	// arrives as an `errors` array next to empty or null data.
	for _, body := range []string{
		`{"errors":[{"message":"You have already bookmarked this Tweet","code":405}],"data":{}}`,
		`{"errors":[{"message":"nope"}],"data":{"tweet_bookmark_put":null}}`,
		`{"errors":[{}]}`,
	} {
		fx.on("POST https://x.com/i/api/graphql/", body)
		for _, s := range steps {
			if err := s.do(); err != nil {
				t.Errorf("%s with body %s: %v", s.name, body, err)
			}
		}
	}
	// Only the request itself fails the call.
	fx.onStatus("/CreateBookmark", 403, `{"errors":[{"message":"forbidden","code":200}]}`)
	if err := c.BookmarkTweet(ctx, "1", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("want ErrForbidden, got %v", err)
	}
}

func TestGetBookmarks(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/Bookmarks?", blcTimeline(
		blcTweetEntry("tweet-1", "1"), blcTweetEntry("tweet-2", "2"), blcTweetEntry("tweet-3", "3"),
		`{"entryId":"tweet-4","content":{"itemContent":{"tweet_results":{"result":{"__typename":"TweetTombstone"}}}}}`,
		blcCursorEntry("cursor-top-0", "TOP"), blcCursorEntry("cursor-bottom-0", "BOT")))

	page, err := c.GetBookmarks(ctx, "", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if blcTweetIDs(page.Items) != "1,2" || page.NextCursor != "BOT" || page.PreviousCursor != "TOP" {
		t.Fatalf("page = %s next=%q prev=%q", blcTweetIDs(page.Items), page.NextCursor, page.PreviousCursor)
	}
	call := fx.last("/Bookmarks?")
	blcWantVars(t, call, `{"count":2,"includePromotedContent":true}`)
	if !strings.Contains(call.Query["features"], `"graphql_timeline_v2_bookmark_timeline":true`) {
		t.Errorf("features = %s", call.Query["features"])
	}

	// The surplus is served before another request goes out.
	if page, err = page.Next(ctx); err != nil || blcTweetIDs(page.Items) != "3" || fx.count("/Bookmarks?") != 1 {
		t.Fatalf("overflow page = %v err=%v requests=%d", page.Items, err, fx.count("/Bookmarks?"))
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	blcWantVars(t, fx.last("/Bookmarks?"), `{"count":2,"includePromotedContent":true,"cursor":"BOT"}`)

	// No count asks for 20.
	if page, err = c.GetBookmarks(ctx, "", 0, ""); err != nil || blcTweetIDs(page.Items) != "1,2,3" {
		t.Fatalf("default page = %v err=%v", page, err)
	}
	blcWantVars(t, fx.last("/Bookmarks?"), `{"count":20,"includePromotedContent":true}`)

	fx.on("/Bookmarks?", `{"data":{}}`)
	if page, err = c.GetBookmarks(ctx, "", 2, ""); err != nil || page.Len() != 0 {
		t.Fatalf("empty: %v %v", page, err)
	}
}

func TestGetBookmarksFolder(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/BookmarkFolderTimeline?", blcTimeline(
		blcTweetEntry("tweet-1", "1"), blcCursorEntry("cursor-top-0", "TOP"), blcCursorEntry("cursor-bottom-0", "BOT")))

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
	call := fx.last("/BookmarkFolderTimeline?")
	blcWantVars(t, call, `{"count":20,"includePromotedContent":true,"bookmark_collection_id":"f1","cursor":"BOT"}`)
	if strings.Contains(call.Query["features"], "graphql_timeline_v2_bookmark_timeline") {
		t.Errorf("folder timeline sent the bookmarks features")
	}
}

func TestBookmarkFolders(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()

	fx.onFunc("/BookmarkFoldersSlice?", func(call fakeCall) (int, string) {
		if strings.Contains(call.Query["variables"], "CUR") {
			return 200, `{"data":{"viewer":{"user_results":{"result":{"bookmark_collections_slice":{
			 "items":[{"id":"f3","name":"Three","media":null}],"slice_info":{}}}}}}}`
		}
		return 200, `{"data":{"viewer":{"user_results":{"result":{"bookmark_collections_slice":{
		 "items":[{"id":"f1","name":"One","media":{"media_key":"k"}},{"id":"f2","name":"Two"}],
		 "slice_info":{"next_cursor":"CUR"}}}}}}}`
	})
	page, err := c.GetBookmarkFolders(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.Items[0].ID != "f1" || page.Items[0].Name != "One" ||
		page.Items[0].Media["media_key"] != "k" || page.Items[1].Media != nil || page.NextCursor != "CUR" {
		t.Fatalf("folders = %v next=%q", page.Items, page.NextCursor)
	}
	blcWantVars(t, fx.last("/BookmarkFoldersSlice?"), `{}`)
	if page, err = page.Next(ctx); err != nil || page.Len() != 1 || page.Items[0].ID != "f3" || page.NextCursor != "" {
		t.Fatalf("second page = %v err=%v", page, err)
	}
	blcWantVars(t, fx.last("/BookmarkFoldersSlice?"), `{"cursor":"CUR"}`)
	// The last page has no cursor: the walk ends without a request.
	if page, err = page.Next(ctx); err != nil || page.Len() != 0 || fx.count("/BookmarkFoldersSlice?") != 2 {
		t.Fatalf("after the last page: %v err=%v", page, err)
	}

	fx.on("/BookmarkFoldersSlice?", `{"errors":[{"message":"boom"}],"data":{"viewer":{}}}`)
	if _, err = c.GetBookmarkFolders(ctx, ""); !errors.Is(err, ErrTwitter) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want the body error, got %v", err)
	}
}

func TestBookmarkFolderMutations(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()

	fx.on("/createBookmarkFolder", `{"data":{"bookmark_collection_create":{"id":"f1","name":"Go","media":null}}}`)
	folder, err := c.CreateBookmarkFolder(ctx, "Go")
	if err != nil || folder.ID != "f1" || folder.Name != "Go" || folder.String() != `<BookmarkFolder id="f1">` {
		t.Fatalf("created %v err=%v", folder, err)
	}
	blcWantVars(t, fx.last("/createBookmarkFolder"), `{"name":"Go"}`)

	fx.on("/EditBookmarkFolder", `{"data":{"bookmark_collection_update":{"id":"f1","name":"Golang"}}}`)
	if folder, err = folder.Edit(ctx, "Golang"); err != nil || folder.Name != "Golang" {
		t.Fatalf("edited %v err=%v", folder, err)
	}
	blcWantVars(t, fx.last("/EditBookmarkFolder"), `{"bookmark_collection_id":"f1","name":"Golang"}`)

	fx.on("POST https://x.com/i/api/graphql/", `{"data":{"done":"Done"}}`)
	if err = folder.Add(ctx, "7"); err != nil {
		t.Fatal(err)
	}
	blcWantVars(t, fx.last("/bookmarkTweetToFolder"), `{"tweet_id":"7","bookmark_collection_id":"f1"}`)
	if err = folder.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	blcWantVars(t, fx.last("/DeleteBookmarkFolder"), `{"bookmark_collection_id":"f1"}`)

	// Folders are Premium-only; everyone else gets code 37 and no data.
	fx.on("/createBookmarkFolder", `{"errors":[{"message":"User is not authorized to use bookmark collections","code":37}]}`)
	_, err = c.CreateBookmarkFolder(ctx, "Go")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 37 || !strings.Contains(apiErr.Message, "not authorized") {
		t.Fatalf("want code 37, got %v", err)
	}
	fx.on("/createBookmarkFolder", `{"data":{}}`)
	if _, err = c.CreateBookmarkFolder(ctx, "Go"); !errors.Is(err, ErrTwitter) {
		t.Fatalf("want ErrTwitter, got %v", err)
	}
	fx.on("/createBookmarkFolder", `{"errors":[{"message":"partial"}],"data":{"bookmark_collection_create":null}}`)
	if _, err = c.CreateBookmarkFolder(ctx, "Go"); !errors.Is(err, ErrTwitter) || !strings.Contains(err.Error(), "no folder") {
		t.Fatalf("want the missing folder error, got %v", err)
	}
	// A refused edit has no folder to build either.
	fx.on("/EditBookmarkFolder", `{"errors":[{"message":"User is not authorized to use bookmark collections","code":37}]}`)
	if _, err = c.EditBookmarkFolder(ctx, "f1", "x"); !errors.As(err, &apiErr) || apiErr.Code != 37 {
		t.Fatalf("want code 37, got %v", err)
	}
}

func TestBlcUserResult(t *testing.T) {
	user := `{"rest_id":"7"}`
	advertiser := `{"rest_id":"666"}`
	for name, entry := range map[string]string{
		"entry": `{"content":{"itemContent":{"promotedMetadata":{"advertiser_results":{"result":` + advertiser + `}},
		 "user_results":{"result":` + user + `}}}}`,
		"module item": `{"item":{"itemContent":{"promotedMetadata":{"advertiser_results":{"result":` + advertiser + `}},
		 "user_results":{"result":` + user + `}}}}`,
		"item content": `{"itemContent":{"promotedMetadata":{"advertiser_results":{"result":` + advertiser + `}},
		 "user_results":{"result":` + user + `}}}`,
		"bare":    `{"promotedMetadata":{"advertiser_results":{"result":` + advertiser + `}},"user_results":{"result":` + user + `}}`,
		"unknown": `{"wrapper":{"result":` + user + `}}`,
	} {
		data, err := decodeJSON([]byte(entry))
		if err != nil {
			t.Fatal(err)
		}
		if got := getStr(blcUserResult(data), "rest_id"); got != "7" {
			t.Errorf("%s: user = %q, want 7", name, got)
		}
	}
	if blcUserResult(map[string]any{"content": map[string]any{}}) != nil {
		t.Error("an entry without a result must read as nil")
	}
}
