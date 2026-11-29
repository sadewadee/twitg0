package timelines

import (
	"context"
	"fmt"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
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
	TweetTypeTweets:  api.GQLUserTweets,
	TweetTypeReplies: api.GQLUserTweetsAndReplies,
	TweetTypeMedia:   api.GQLUserMedia,
	TweetTypeLikes:   api.GQLUserLikes,
}

// timelineConversationIDs lists every tweet id of a conversation module,
// when X ships them. content is the entry's `content`.
func timelineConversationIDs(content any) []string {
	return jsonx.Strs(content, "metadata", "conversationMetadata", "allTweetIds")
}

// timelineConversationAuthorID is the author id of one item inside a
// profile-conversation module.
func timelineConversationAuthorID(item any) string {
	result := jsonx.Map(item, "item", "itemContent", "tweet_results", "result")
	// TweetWithVisibilityResults nests the real tweet one level down; read
	// at the outer level the author comes back empty, the user's own reply
	// is filed as somebody else's and the Replies tab hands back the wrong
	// tweet.
	if inner := jsonx.Map(result, "tweet"); inner != nil {
		result = inner
	}
	return jsonx.Str(result, "core", "user_results", "result", "rest_id")
}

// timelineCursor is the value of the first cursor-<kind> entry ("top" or
// "bottom"), or "".
func timelineCursor(entries []any, kind string) string {
	for _, e := range entries {
		if strings.HasPrefix(jsonx.Str(e, "entryId"), "cursor-"+kind) {
			return jsonx.Str(e, "content", "value")
		}
	}
	return ""
}

// timelineTweets builds the tweets of the given entries / module items,
// leaving out the ones that are not complete tweets.
func timelineTweets(c *twitg0.Client, nodes []any) []*tweets.Tweet {
	var out []*tweets.Tweet
	for _, n := range nodes {
		if t := tweets.FromData(c, n); t != nil {
			out = append(out, t)
		}
	}
	return out
}

// timelineSameAuthor reports whether every one of tweets was written by the
// author of t.
func timelineSameAuthor(t *tweets.Tweet, tweetsList []*tweets.Tweet) bool {
	for _, r := range tweetsList {
		if r.User == nil || t.User == nil || r.User.ID != t.User.ID {
			return false
		}
	}
	return true
}

// GetUserTweets reads one tab of a user's profile. Pass "" as cursor for the
// first page and use Result.Next / Result.Previous for the others; a count
// of 0 asks for 40. tweetType is matched case-insensitively.
//
// Tweets that arrive in a conversation module carry the rest of the module
// in Replies (and in Thread when the user wrote all of it) and the module's
// tweet ids in ConversationIDs. On the first page of the Tweets tab the
// pinned tweet comes first.
//
// It returns ErrUserUnavailable for a protected, suspended or deactivated
// account.
func GetUserTweets(ctx context.Context, c *twitg0.Client, userID string, tweetType TweetType, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	if s := string(tweetType); s != "" {
		tweetType = TweetType(strings.ToUpper(s[:1]) + strings.ToLower(s[1:]))
	}
	endpoint, ok := timelineUserTweetsEndpoints[tweetType]
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid tweet type %q; expected one of Tweets, Replies, Media, Likes", tweetType)
	}
	if count <= 0 {
		count = 40
	}
	v := core.Vars{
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
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, api.Features, nil)
	if err != nil {
		return nil, err
	}

	// A protected (or suspended / deactivated) account answers with a bare
	// UserUnavailable result and no timeline at all, which would otherwise
	// read as an account that simply has not tweeted.
	if userResult := jsonx.Map(resp, "data", "user", "result"); jsonx.Str(userResult, "__typename") == "UserUnavailable" {
		return nil, core.NewErr(twitg0.ErrUserUnavailable, "%s",
			jsonx.FirstNonEmpty(jsonx.Str(userResult, "message"), "the account is protected, suspended or deactivated"))
	}

	instructions := jsonx.FindFirstSlice(resp, "instructions")
	if len(instructions) == 0 {
		return core.EmptyResult[*tweets.Tweet](), nil
	}

	// An account with no visible tweets returns a timeline without entries
	// or cursors; everything below copes with an empty list.
	items := jsonx.FindFirstSlice(instructions, "entries")
	next := timelineCursor(items, "bottom")
	prev := timelineCursor(items, "top")

	if tweetType == TweetTypeMedia {
		if cursor == "" {
			// The first page is one grid module among the entries.
			var grid []any
			for _, e := range items {
				if jsonx.Has(e, "content", "items") {
					grid = jsonx.Slice(e, "content", "items")
					break
				}
			}
			items = grid
		} else {
			// Later pages append to that module. TimelineAddToModule is
			// rarely the first instruction, so it has to be searched for.
			items = jsonx.FindFirstSlice(instructions, "moduleItems")
		}
	}

	var tweetsList []*tweets.Tweet

	// A pinned tweet arrives in its own TimelinePinEntry instruction rather
	// than among the entries. It belongs at the top, the way the profile
	// shows it, and only on the first page - otherwise every page would
	// repeat it.
	pinned := map[string]bool{}
	if tweetType == TweetTypeTweets && cursor == "" {
		for i := range instructions {
			if jsonx.Str(instructions, i, "type") != "TimelinePinEntry" {
				continue
			}
			if t := tweets.FromData(c, jsonx.Map(instructions, i, "entry", "content", "itemContent")); t != nil {
				pinned[t.ID] = true
				tweetsList = append(tweetsList, t)
			}
		}
	}

	for _, item := range items {
		entryID := jsonx.Str(item, "entryId")
		if !strings.HasPrefix(entryID, "tweet") && !strings.HasPrefix(entryID, "profile-conversation") &&
			!strings.HasPrefix(entryID, "profile-grid") {
			continue
		}
		content := jsonx.Map(item, "content")
		convIDs := timelineConversationIDs(content)

		node := item
		var replies *twitg0.Result[*tweets.Tweet] // stays nil outside a conversation module
		if strings.HasPrefix(entryID, "profile-conversation") {
			module := jsonx.Slice(content, "items")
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
					replies = core.NewResult(timelineTweets(c, others), 0, "", "", nil)
					// Every reply the user made in the conversation is
					// emitted, not just the last: a self-thread under
					// someone else's post would otherwise lose all but its
					// final tweet.
					for _, t := range timelineTweets(c, own[:len(own)-1]) {
						t.Replies = replies
						t.ConversationIDs = convIDs
						if !pinned[t.ID] {
							tweetsList = append(tweetsList, t)
						}
					}
					node = own[len(own)-1]
				}
			} else {
				replies = core.NewResult(timelineTweets(c, module[1:]), 0, "", "", nil)
			}
		}

		t := tweets.FromData(c, node)
		if t == nil {
			continue
		}
		t.Replies = replies
		t.ConversationIDs = convIDs
		// Only a module where every item has the same author is a thread.
		// On the Replies tab the module also carries the tweet being replied
		// to, written by somebody else.
		if replies != nil && len(replies.Items) > 0 && timelineSameAuthor(t, replies.Items) {
			t.Thread = append([]*tweets.Tweet{t}, replies.Items...)
		}
		// X usually keeps the pinned tweet out of the entries, but not when
		// it heads a conversation module - then it arrives twice and the
		// copy injected above already covers it.
		if pinned[t.ID] {
			continue
		}
		tweetsList = append(tweetsList, t)
	}

	return core.NewResult(tweetsList, count, next, prev, func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return GetUserTweets(ctx, c, userID, tweetType, count, cur)
	}), nil
}

// GetUserHighlights reads the Highlights tab of a user's profile; a count of
// 0 asks for 20.
//
// Every tweet entry of the page yields an item, in X's order: the item of an
// entry X sent without a readable tweet (a tombstone, a withheld tweet) is
// nil, so check before use.
func GetUserHighlights(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	if count <= 0 {
		count = 20
	}
	v := core.Vars{
		"userId":                 userID,
		"count":                  count,
		"includePromotedContent": true,
		"withVoice":              true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLUserHighlightsTweets, v, api.UserHighlightsTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	instruction := jsonx.FindEntryByType(jsonx.FindFirstSlice(resp, "instructions"), "TimelineAddEntries")
	if instruction == nil {
		return core.EmptyResult[*tweets.Tweet](), nil
	}
	var next, prev string
	var tweetsList []*tweets.Tweet
	for _, entry := range jsonx.Slice(instruction, "entries") {
		switch id := jsonx.Str(entry, "entryId"); {
		case strings.HasPrefix(id, "tweet"):
			tweetsList = append(tweetsList, tweets.FromData(c, entry))
		case strings.HasPrefix(id, "cursor-top"):
			prev = jsonx.Str(entry, "content", "value")
		case strings.HasPrefix(id, "cursor-bottom"):
			next = jsonx.Str(entry, "content", "value")
		}
	}
	// X treats count as a hint on this endpoint too; NewResult trims and
	// hands the surplus back through Next.
	return core.NewResult(tweetsList, count, next, prev, func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return GetUserHighlights(ctx, c, userID, count, cur)
	}), nil
}

// homeTimeline reads one of the two home tabs. With expandModules the tweets
// inside conversation modules are returned as well, each tagged with the
// module's ConversationIDs; without it only stand-alone tweet entries are.
func homeTimeline(ctx context.Context, c *twitg0.Client, endpoint string, expandModules bool, seenTweetIDs []string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	if count <= 0 {
		count = 20
	}
	if seenTweetIDs == nil {
		seenTweetIDs = []string{} // X wants a list, not null
	}
	v := core.Vars{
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
	resp, _, err := core.From(c).GQLPost(ctx, endpoint, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	items := jsonx.FindFirstSlice(resp, "entries")
	var tweetsList []*tweets.Tweet
	for _, item := range items {
		content := jsonx.Map(item, "content")
		if expandModules && jsonx.Has(content, "items") { // home-conversation entries
			convIDs := timelineConversationIDs(content)
			for _, sub := range jsonx.Slice(content, "items") {
				if !jsonx.Has(sub, "item", "itemContent") {
					continue
				}
				if t := tweets.FromData(c, sub); t != nil {
					t.ConversationIDs = convIDs
					tweetsList = append(tweetsList, t)
				}
			}
			continue
		}
		if !jsonx.Has(content, "itemContent") {
			continue
		}
		if t := tweets.FromData(c, item); t != nil {
			tweetsList = append(tweetsList, t)
		}
	}
	// X ignores count on the home timeline - it keeps returning ~28 whatever
	// was asked for - so newResult trims and buffers the surplus.
	return core.NewResult(tweetsList, count, jsonx.LastCursor(items), "", func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return homeTimeline(ctx, c, endpoint, expandModules, seenTweetIDs, count, cur)
	}), nil
}

// GetHome reads Home -> For You. seenTweetIDs may be nil; it tells X
// which tweets the reader has already been shown. A count of 0 asks for 20.
func GetHome(ctx context.Context, c *twitg0.Client, seenTweetIDs []string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return homeTimeline(ctx, c, api.GQLHomeTimeline, false, seenTweetIDs, count, cursor)
}

// GetLatest reads Home -> Following. seenTweetIDs may be nil; a count of 0
// asks for 20. Tweets that arrive inside a conversation module are returned
// individually, with ConversationIDs set.
func GetLatest(ctx context.Context, c *twitg0.Client, seenTweetIDs []string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return homeTimeline(ctx, c, api.GQLHomeLatestTimeline, true, seenTweetIDs, count, cursor)
}
