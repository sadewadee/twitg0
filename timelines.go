package twitg0

import (
	"context"
	"fmt"
	"strings"
)

// TweetType selects the profile tab GetUserTweets reads.
type TweetType string

const (
	TweetTypeTweets  TweetType = "Tweets"
	TweetTypeReplies TweetType = "Replies"
	TweetTypeMedia   TweetType = "Media"
	TweetTypeLikes   TweetType = "Likes"
)

var timelineUserTweetsEndpoints = map[TweetType]string{
	TweetTypeTweets:  gqlUserTweets,
	TweetTypeReplies: gqlUserTweetsAndReplies,
	TweetTypeMedia:   gqlUserMedia,
	TweetTypeLikes:   gqlUserLikes,
}

// timelineConversationIDs lists every tweet id of a conversation module,
// when X ships them. content is the entry's `content`.
func timelineConversationIDs(content any) []string {
	return getStrSlice(content, "metadata", "conversationMetadata", "allTweetIds")
}

// timelineConversationAuthorID is the author id of one item inside a
// profile-conversation module.
func timelineConversationAuthorID(item any) string {
	result := getMap(item, "item", "itemContent", "tweet_results", "result")
	// TweetWithVisibilityResults nests the real tweet one level down; read
	// at the outer level the author comes back empty, the user's own reply
	// is filed as somebody else's and the Replies tab hands back the wrong
	// tweet.
	if inner := getMap(result, "tweet"); inner != nil {
		result = inner
	}
	return getStr(result, "core", "user_results", "result", "rest_id")
}

// timelineCursor is the value of the first cursor-<kind> entry ("top" or
// "bottom"), or "".
func timelineCursor(entries []any, kind string) string {
	for _, e := range entries {
		if strings.HasPrefix(getStr(e, "entryId"), "cursor-"+kind) {
			return getStr(e, "content", "value")
		}
	}
	return ""
}

// timelineTweets builds the tweets of the given entries / module items,
// leaving out the ones that are not complete tweets.
func timelineTweets(c *Client, nodes []any) []*Tweet {
	var out []*Tweet
	for _, n := range nodes {
		if t := tweetFromData(c, n); t != nil {
			out = append(out, t)
		}
	}
	return out
}

// timelineSameAuthor reports whether every one of tweets was written by the
// author of t.
func timelineSameAuthor(t *Tweet, tweets []*Tweet) bool {
	for _, r := range tweets {
		if r.User == nil || t.User == nil || r.User.ID != t.User.ID {
			return false
		}
	}
	return true
}

// GetUserTweets reads one tab of a user's profile. Pass "" as cursor for the
// first page and use Result.Next / Result.Previous for the others; a count
// of 0 asks for 40.
//
// Tweets that arrive in a conversation module carry the rest of the module
// in Replies (and in Thread when the user wrote all of it) and the module's
// tweet ids in ConversationIDs. On the first page of the Tweets tab the
// pinned tweet comes first.
//
// It returns ErrUserUnavailable for a protected, suspended or deactivated
// account.
func (c *Client) GetUserTweets(ctx context.Context, userID string, tweetType TweetType, count int, cursor string) (*Result[*Tweet], error) {
	tweetType = TweetType(searchCapitalize(string(tweetType)))
	endpoint, ok := timelineUserTweetsEndpoints[tweetType]
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid tweet type %q; expected one of Tweets, Replies, Media, Likes", tweetType)
	}
	if count <= 0 {
		count = 40
	}
	v := vars{
		"userId":                                 userID,
		"count":                                  count,
		"includePromotedContent":                 true,
		"withQuickPromoteEligibilityTweetFields": true,
		"withVoice":                              true,
		"withV2Timeline":                         true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, features, nil)
	if err != nil {
		return nil, err
	}

	// A protected (or suspended / deactivated) account answers with a bare
	// UserUnavailable result and no timeline at all, which would otherwise
	// read as an account that simply has not tweeted.
	if userResult := getMap(resp, "data", "user", "result"); getStr(userResult, "__typename") == "UserUnavailable" {
		return nil, newErr(ErrUserUnavailable, "%s",
			firstNonEmpty(getStr(userResult, "message"), "the account is protected, suspended or deactivated"))
	}

	instructions := findFirstSlice(resp, "instructions")
	if len(instructions) == 0 {
		return emptyResult[*Tweet](), nil
	}

	// An account with no visible tweets returns a timeline without entries
	// or cursors; everything below copes with an empty list.
	items := findFirstSlice(instructions, "entries")
	next := timelineCursor(items, "bottom")
	prev := timelineCursor(items, "top")

	if tweetType == TweetTypeMedia {
		if cursor == "" {
			// The first page is one grid module among the entries.
			var grid []any
			for _, e := range items {
				if has(e, "content", "items") {
					grid = getSlice(e, "content", "items")
					break
				}
			}
			items = grid
		} else {
			// Later pages append to that module. TimelineAddToModule is
			// rarely the first instruction, so it has to be searched for.
			items = findFirstSlice(instructions, "moduleItems")
		}
	}

	var tweets []*Tweet

	// A pinned tweet arrives in its own TimelinePinEntry instruction rather
	// than among the entries. It belongs at the top, the way the profile
	// shows it, and only on the first page - otherwise every page would
	// repeat it.
	pinned := map[string]bool{}
	if tweetType == TweetTypeTweets && cursor == "" {
		for i := range instructions {
			if getStr(instructions, i, "type") != "TimelinePinEntry" {
				continue
			}
			if t := tweetFromData(c, getMap(instructions, i, "entry", "content", "itemContent")); t != nil {
				pinned[t.ID] = true
				tweets = append(tweets, t)
			}
		}
	}

	for _, item := range items {
		entryID := getStr(item, "entryId")
		if !strings.HasPrefix(entryID, "tweet") && !strings.HasPrefix(entryID, "profile-conversation") &&
			!strings.HasPrefix(entryID, "profile-grid") {
			continue
		}
		content := getMap(item, "content")
		convIDs := timelineConversationIDs(content)

		node := item
		var replies *Result[*Tweet] // stays nil outside a conversation module
		if strings.HasPrefix(entryID, "profile-conversation") {
			module := getSlice(content, "items")
			if len(module) == 0 {
				continue
			}
			node = module[0]
			if tweetType == TweetTypeReplies {
				// On the Replies tab a conversation reads [what was replied
				// to, the user's reply], so the first item is somebody
				// else's tweet - the opposite of what the tab is for. Emit
				// the user's own items and keep the rest as context.
				var own, others []any
				for _, m := range module {
					if timelineConversationAuthorID(m) == userID {
						own = append(own, m)
					} else {
						others = append(others, m)
					}
				}
				if len(own) > 0 {
					replies = newResult(timelineTweets(c, others), 0, "", "", nil)
					// Every reply the user made in the conversation is
					// emitted, not just the last: a self-thread under
					// someone else's post would otherwise lose all but its
					// final tweet.
					for _, t := range timelineTweets(c, own[:len(own)-1]) {
						t.Replies = replies
						t.ConversationIDs = convIDs
						if !pinned[t.ID] {
							tweets = append(tweets, t)
						}
					}
					node = own[len(own)-1]
				}
			} else {
				replies = newResult(timelineTweets(c, module[1:]), 0, "", "", nil)
			}
		}

		t := tweetFromData(c, node)
		if t == nil {
			continue
		}
		t.Replies = replies
		t.ConversationIDs = convIDs
		// Only a module where every item has the same author is a thread.
		// On the Replies tab the module also carries the tweet being replied
		// to, written by somebody else.
		if replies != nil && len(replies.Items) > 0 && timelineSameAuthor(t, replies.Items) {
			t.Thread = append([]*Tweet{t}, replies.Items...)
		}
		// X usually keeps the pinned tweet out of the entries, but not when
		// it heads a conversation module - then it arrives twice and the
		// copy injected above already covers it.
		if pinned[t.ID] {
			continue
		}
		tweets = append(tweets, t)
	}

	return newResult(tweets, count, next, prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetUserTweets(ctx, userID, tweetType, count, cur)
	}), nil
}

// GetUserHighlightsTweets reads the Highlights tab of a user's profile; a
// count of 0 asks for 20.
//
// Every tweet entry of the page yields an item, in X's order: the item of an
// entry X sent without a readable tweet (a tombstone, a withheld tweet) is
// nil, so check before use.
func (c *Client) GetUserHighlightsTweets(ctx context.Context, userID string, count int, cursor string) (*Result[*Tweet], error) {
	if count <= 0 {
		count = 20
	}
	v := vars{
		"userId":                 userID,
		"count":                  count,
		"includePromotedContent": true,
		"withVoice":              true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlUserHighlightsTweets, v, userHighlightsTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	instruction := findEntryByType(findFirstSlice(resp, "instructions"), "TimelineAddEntries")
	if instruction == nil {
		return emptyResult[*Tweet](), nil
	}
	var next, prev string
	var tweets []*Tweet
	for _, entry := range getSlice(instruction, "entries") {
		switch id := getStr(entry, "entryId"); {
		case strings.HasPrefix(id, "tweet"):
			tweets = append(tweets, tweetFromData(c, entry))
		case strings.HasPrefix(id, "cursor-top"):
			prev = getStr(entry, "content", "value")
		case strings.HasPrefix(id, "cursor-bottom"):
			next = getStr(entry, "content", "value")
		}
	}
	// X treats count as a hint on this endpoint too; newResult trims and
	// hands the surplus back through Next.
	return newResult(tweets, count, next, prev, func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetUserHighlightsTweets(ctx, userID, count, cur)
	}), nil
}

// homeTimeline reads one of the two home tabs. With expandModules the tweets
// inside conversation modules are returned as well, each tagged with the
// module's ConversationIDs; without it only stand-alone tweet entries are.
func (c *Client) homeTimeline(ctx context.Context, endpoint string, expandModules bool, seenTweetIDs []string, count int, cursor string) (*Result[*Tweet], error) {
	if count <= 0 {
		count = 20
	}
	if seenTweetIDs == nil {
		seenTweetIDs = []string{} // X wants a list, not null
	}
	v := vars{
		"count":                  count,
		"includePromotedContent": true,
		"latestControlAvailable": true,
		"requestContext":         "launch",
		"withCommunity":          true,
		"seenTweetIds":           seenTweetIDs,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlPost(ctx, endpoint, v, features, nil)
	if err != nil {
		return nil, err
	}
	items := findFirstSlice(resp, "entries")
	var tweets []*Tweet
	for _, item := range items {
		content := getMap(item, "content")
		if expandModules && has(content, "items") { // home-conversation entries
			convIDs := timelineConversationIDs(content)
			for _, sub := range getSlice(content, "items") {
				if !has(sub, "item", "itemContent") {
					continue
				}
				if t := tweetFromData(c, sub); t != nil {
					t.ConversationIDs = convIDs
					tweets = append(tweets, t)
				}
			}
			continue
		}
		if !has(content, "itemContent") {
			continue
		}
		if t := tweetFromData(c, item); t != nil {
			tweets = append(tweets, t)
		}
	}
	// X ignores count on the home timeline - it keeps returning ~28 whatever
	// was asked for - so newResult trims and buffers the surplus.
	return newResult(tweets, count, lastCursor(items), "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.homeTimeline(ctx, endpoint, expandModules, seenTweetIDs, count, cur)
	}), nil
}

// GetTimeline reads Home -> For You. seenTweetIDs may be nil; it tells X
// which tweets the reader has already been shown. A count of 0 asks for 20.
func (c *Client) GetTimeline(ctx context.Context, seenTweetIDs []string, count int, cursor string) (*Result[*Tweet], error) {
	return c.homeTimeline(ctx, gqlHomeTimeline, false, seenTweetIDs, count, cursor)
}

// GetLatestTimeline reads Home -> Following. seenTweetIDs may be nil; a
// count of 0 asks for 20. Tweets that arrive inside a conversation module
// are returned individually, with ConversationIDs set.
func (c *Client) GetLatestTimeline(ctx context.Context, seenTweetIDs []string, count int, cursor string) (*Result[*Tweet], error) {
	return c.homeTimeline(ctx, gqlHomeLatestTimeline, true, seenTweetIDs, count, cursor)
}

// GetTweets reads one tab of the user's profile; see Client.GetUserTweets.
func (u *User) GetTweets(ctx context.Context, tweetType TweetType, count int, cursor string) (*Result[*Tweet], error) {
	if u.client == nil {
		return nil, errDetached
	}
	return u.client.GetUserTweets(ctx, u.ID, tweetType, count, cursor)
}

// GetHighlightsTweets reads the Highlights tab of the user's profile.
func (u *User) GetHighlightsTweets(ctx context.Context, count int, cursor string) (*Result[*Tweet], error) {
	if u.client == nil {
		return nil, errDetached
	}
	return u.client.GetUserHighlightsTweets(ctx, u.ID, count, cursor)
}
