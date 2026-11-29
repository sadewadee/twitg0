package twitg0

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var errTweetReadDetached = errors.New("twitg0: this object is not attached to a client")

// tweetReadResultPaths are the places a tweet result sits in, relative to a
// timeline entry, a module item, an itemContent or a bare wrapper.
var tweetReadResultPaths = [][]any{
	{"content", "itemContent", "tweet_results"},
	{"item", "itemContent", "tweet_results"},
	{"itemContent", "tweet_results"},
	{"tweet_results"},
}

// tweetReadFromNode builds the tweet carried by a timeline entry, a module
// item or an itemContent; for a module entry that is the tweet of its first
// item that has one. It returns nil when there is no complete tweet.
//
// The known paths are tried before the generic search tweetFromData does: a
// promoted tweet also carries promotedMetadata.advertiser_results.result,
// and that key sorts before tweet_results, so the search alone would land on
// the advertiser and drop the tweet.
func tweetReadFromNode(c *Client, node any) *Tweet {
	for _, path := range tweetReadResultPaths {
		if wrapper := getMap(node, path...); has(wrapper, "result") {
			return tweetFromData(c, wrapper)
		}
	}
	for _, it := range getSlice(node, "content", "items") {
		if wrapper := getMap(it, "item", "itemContent", "tweet_results"); has(wrapper, "result") {
			return tweetFromData(c, wrapper)
		}
	}
	return tweetFromData(c, node)
}

// tweetReadDisplayType is the tweetDisplayType of an entry: its own, or for
// a conversation module that of the first item carrying one.
func tweetReadDisplayType(entry any) string {
	if d := getStr(entry, "content", "itemContent", "tweetDisplayType"); d != "" {
		return d
	}
	for _, it := range getSlice(entry, "content", "items") {
		if d := getStr(it, "item", "itemContent", "tweetDisplayType"); d != "" {
			return d
		}
	}
	return ""
}

// tweetReadTrailingCursor is the cursor of the last entry when that entry is
// a cursor at all. X serves it as either content.itemContent.value (legacy)
// or a flat content.value (TimelineTimelineCursor without the itemContent
// wrapper); lastCursor reads both.
func tweetReadTrailingCursor(entries []any) string {
	if !strings.HasPrefix(getStr(entries, -1, "entryId"), "cursor") {
		return ""
	}
	return lastCursor(entries)
}

func (c *Client) tweetDetail(ctx context.Context, tweetID, cursor string) (any, error) {
	v := vars{
		"focalTweetId":                           tweetID,
		"with_rux_injections":                    false,
		"includePromotedContent":                 true,
		"withCommunity":                          true,
		"withQuickPromoteEligibilityTweetFields": true,
		"withBirdwatchNotes":                     true,
		"withVoice":                              true,
		"withV2Timeline":                         true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlTweetDetail, v, features,
		vars{"fieldToggles": vars{"withAuxiliaryUserLabels": false}})
	return resp, err
}

// getMoreReplies fetches a further page of top-level replies to a tweet.
func (c *Client) getMoreReplies(ctx context.Context, tweetID, cursor string) (*Result[*Tweet], error) {
	resp, err := c.tweetDetail(ctx, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	var tweets []*Tweet
	for _, entry := range entries {
		id := getStr(entry, "entryId")
		if strings.HasPrefix(id, "cursor") || strings.HasPrefix(id, "label") {
			continue
		}
		if t := tweetReadFromNode(c, entry); t != nil {
			tweets = append(tweets, t)
		}
	}
	return newResult(tweets, 0, tweetReadTrailingCursor(entries), "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.getMoreReplies(ctx, tweetID, cur)
	}), nil
}

// showMoreReplies expands a "show more replies" cursor inside one reply
// thread. X answers with the remaining items in one go, so there is no
// further page.
func (c *Client) showMoreReplies(ctx context.Context, tweetID, cursor string) (*Result[*Tweet], error) {
	resp, err := c.tweetDetail(ctx, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	var tweets []*Tweet
	for _, item := range findFirstSlice(resp, "moduleItems") {
		if !strings.Contains(getStr(item, "entryId"), "tweet") {
			continue
		}
		if t := tweetReadFromNode(c, item); t != nil {
			tweets = append(tweets, t)
		}
	}
	return newResult(tweets, 0, "", "", nil), nil
}

// GetTweetByID fetches a tweet together with its conversation: ReplyTo holds
// the tweets above it, Replies the reply threads below it (each with its own
// Replies), RelatedTweets the "discover more" module and Thread the author's
// self-thread when the tweet heads one. Pass "" as cursor; a cursor resumes
// the conversation at a later position.
//
// It returns ErrTweetUnavailable when the tweet does not exist or is hidden
// from the account.
func (c *Client) GetTweetByID(ctx context.Context, tweetID, cursor string) (*Tweet, error) {
	resp, err := c.tweetDetail(ctx, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	if errs := fatalErrors(resp, "entries"); len(errs) > 0 {
		return nil, newErr(ErrTweetUnavailable, "%s",
			firstNonEmpty(getStr(errs, 0, "message"), "the tweet is not available"))
	}

	entries := findFirstSlice(resp, "entries")
	var tweet *Tweet
	var replyTo, replies, related []*Tweet

	for _, entry := range entries {
		id := getStr(entry, "entryId")
		if strings.HasPrefix(id, "cursor") {
			continue
		}
		t := tweetReadFromNode(c, entry)
		if t == nil {
			continue
		}
		switch {
		case strings.HasPrefix(id, "tweetdetailrelatedtweets"):
			related = append(related, t)
		case id == "tweet-"+tweetID:
			tweet = t
		case tweet == nil:
			replyTo = append(replyTo, t)
		default:
			// A reply thread: the entry's first item is the reply itself,
			// the rest are the replies to it and, when X held some back, a
			// "show more" cursor.
			var sub []*Tweet
			var showMore string
			items := getSlice(entry, "content", "items")
			for i := 1; i < len(items); i++ {
				itemID := getStr(items[i], "entryId")
				if strings.Contains(itemID, "tweetcomposer") {
					continue
				}
				if strings.Contains(itemID, "tweet") {
					r := tweetReadFromNode(c, items[i])
					if r == nil {
						continue
					}
					sub = append(sub, r)
				}
				if strings.Contains(itemID, "cursor") {
					showMore = getStr(items[i], "item", "itemContent", "value")
				}
			}
			t.Replies = newResult(sub, 0, showMore, "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
				return c.showMoreReplies(ctx, tweetID, cur)
			})
			replies = append(replies, t)

			if tweetReadDisplayType(entry) == "SelfThread" {
				// Thread means the same on every builder: the author's
				// chain, oldest first, the tweet itself included.
				tweet.Thread = append([]*Tweet{tweet, t}, sub...)
			}
		}
	}

	if tweet == nil {
		// X answers a nonexistent or hidden id with a timeline that has no
		// tweet entry and no `errors`.
		return nil, newErr(ErrTweetUnavailable, "no tweet with id %q is available", tweetID)
	}

	tweet.Replies = newResult(replies, 0, tweetReadTrailingCursor(entries), "", func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.getMoreReplies(ctx, tweetID, cur)
	})
	tweet.ReplyTo = replyTo
	tweet.RelatedTweets = related
	return tweet, nil
}

var tweetReadURLRe = regexp.MustCompile(`/status(?:es)?/(\d+)`)

// GetTweetByURL fetches a tweet by its URL, e.g.
// https://x.com/user/status/1519480761749016577. Query strings, trailing
// paths such as /photo/1 and twitter.com / fxtwitter.com style hosts are all
// accepted.
func (c *Client) GetTweetByURL(ctx context.Context, tweetURL string) (*Tweet, error) {
	m := tweetReadURLRe.FindStringSubmatch(tweetURL)
	if m == nil {
		return nil, fmt.Errorf("twitg0: not a tweet URL: %q", tweetURL)
	}
	return c.GetTweetByID(ctx, m[1], "")
}

// GetThread returns a whole self-thread, oldest first, from any tweet inside
// it. A tweet that is not part of a thread comes back alone.
//
// No single call returns the full thread: asking about the head gives the
// continuation but not its ancestors, asking about the tail gives the
// ancestors but no continuation. This stitches ReplyTo, the tweet and Thread
// together and drops what anybody else wrote.
func (c *Client) GetThread(ctx context.Context, tweetID string) ([]*Tweet, error) {
	tweet, err := c.GetTweetByID(ctx, tweetID, "")
	if err != nil {
		return nil, err
	}
	authorID := tweetReadAuthorID(tweet)
	var chain []*Tweet
	seen := map[string]bool{}
	for _, part := range [][]*Tweet{tweet.ReplyTo, {tweet}, tweet.Thread} {
		for _, t := range part {
			if seen[t.ID] || (authorID != "" && tweetReadAuthorID(t) != authorID) {
				continue
			}
			seen[t.ID] = true
			chain = append(chain, t)
		}
	}
	return chain, nil
}

func tweetReadAuthorID(t *Tweet) string {
	if t.User == nil {
		return ""
	}
	return t.User.ID
}

// GetTweetsByIDs fetches several tweets in one request. Tweets X does not
// return (deleted, protected, tombstoned) are left out, so the result can be
// shorter than ids.
func (c *Client) GetTweetsByIDs(ctx context.Context, ids []string) ([]*Tweet, error) {
	if ids == nil {
		ids = []string{}
	}
	resp, _, err := c.gqlGet(ctx, gqlTweetResultsByRestIds, vars{
		"tweetIds":               ids,
		"includePromotedContent": true,
		"withBirdwatchNotes":     true,
		"withVoice":              true,
		"withCommunity":          true,
	}, tweetResultsByRestIdsFeatures, nil)
	if err != nil {
		return nil, err
	}
	var tweets []*Tweet
	for _, r := range getSlice(resp, "data", "tweetResult") {
		if t := tweetFromData(c, r); t != nil {
			tweets = append(tweets, t)
		}
	}
	return tweets, nil
}

// GetSimilarTweets returns tweets similar to the given one (X Premium only).
func (c *Client) GetSimilarTweets(ctx context.Context, tweetID string) ([]*Tweet, error) {
	resp, _, err := c.gqlGet(ctx, gqlSimilarPosts, vars{"tweet_id": tweetID}, similarPostsFeatures, nil)
	if err != nil {
		return nil, err
	}
	var tweets []*Tweet
	for _, item := range findFirstSlice(resp, "entries") {
		if !strings.HasPrefix(getStr(item, "entryId"), "tweet") {
			continue
		}
		if t := tweetReadFromNode(c, item); t != nil {
			tweets = append(tweets, t)
		}
	}
	return tweets, nil
}

// tweetEngagements lists the users behind one kind of engagement with a
// tweet; endpoint picks which (retweeters, favoriters).
func (c *Client) tweetEngagements(ctx context.Context, endpoint, tweetID string, count int, cursor string) (*Result[*User], error) {
	v := vars{"tweetId": tweetID, "count": count, "includePromotedContent": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, features, nil)
	if err != nil {
		return nil, err
	}
	items := findFirstSlice(resp, "entries")
	if len(items) == 0 {
		return emptyResult[*User](), nil
	}
	var users []*User
	for _, item := range items {
		if !strings.HasPrefix(getStr(item, "entryId"), "user") {
			continue
		}
		data := getMap(item, "content", "itemContent", "user_results", "result")
		if data == nil {
			data = findFirstMap(item, "result")
		}
		if data != nil {
			users = append(users, newUser(c, data))
		}
	}
	return newResult(users, count, lastCursor(items), cursorAt(items, -2), func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.tweetEngagements(ctx, endpoint, tweetID, count, cur)
	}), nil
}

// GetRetweeters lists the users who retweeted a tweet.
func (c *Client) GetRetweeters(ctx context.Context, tweetID string, count int, cursor string) (*Result[*User], error) {
	return c.tweetEngagements(ctx, gqlRetweeters, tweetID, count, cursor)
}

// GetFavoriters lists the users who liked a tweet.
func (c *Client) GetFavoriters(ctx context.Context, tweetID string, count int, cursor string) (*Result[*User], error) {
	return c.tweetEngagements(ctx, gqlFavoriters, tweetID, count, cursor)
}

// CommunityNote is a full community note, as opposed to the summary a tweet
// carries in Tweet.CommunityNote.
type CommunityNote struct {
	ID                 string
	Text               string
	MisleadingTags     []string
	TrustworthySources bool
	HelpfulTags        []string
	CreatedAt          int64 // timestamp as X sends it
	CanAppeal          bool
	AppealStatus       string
	IsMediaNote        bool
	MediaNoteMatches   string
	BirdwatchProfile   map[string]any // the author's contributor profile
	TweetID            string         // the tweet the note is attached to

	// Raw is the payload the note was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newCommunityNote(c *Client, data map[string]any) *CommunityNote {
	v1 := getMap(data, "data_v1")
	return &CommunityNote{
		client: c, Raw: data,
		ID:                 getStr(data, "rest_id"),
		Text:               getStr(v1, "summary", "text"),
		MisleadingTags:     getStrSlice(v1, "misleading_tags"),
		TrustworthySources: getBool(v1, "trustworthy_sources"),
		HelpfulTags:        getStrSlice(data, "helpful_tags"),
		CreatedAt:          getInt(data, "created_at"),
		CanAppeal:          getBool(data, "can_appeal"),
		AppealStatus:       getStr(data, "appeal_status"),
		IsMediaNote:        getBool(data, "is_media_note"),
		MediaNoteMatches:   getStr(data, "media_note_matches"),
		BirdwatchProfile:   getMap(data, "birdwatch_profile"),
		TweetID:            getStr(data, "tweet_results", "result", "rest_id"),
	}
}

func (n *CommunityNote) String() string { return `<CommunityNote id="` + n.ID + `">` }

// Update re-fetches the note in place.
func (n *CommunityNote) Update(ctx context.Context) error {
	if n.client == nil {
		return errTweetReadDetached
	}
	fresh, err := n.client.GetCommunityNote(ctx, n.ID)
	if err != nil {
		return err
	}
	*n = *fresh
	return nil
}

// GetCommunityNote fetches a community note by id. It returns ErrNotFound
// when there is no such note and ErrTwitter when the id is not a note id.
func (c *Client) GetCommunityNote(ctx context.Context, noteID string) (*CommunityNote, error) {
	resp, _, err := c.gqlGet(ctx, gqlFetchCommunityNote, vars{"note_id": noteID}, communityNoteFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := getMap(resp, "data", "birdwatch_note_by_rest_id")
	if data == nil {
		return nil, newErr(ErrNotFound, "no community note with id %q", noteID)
	}
	if !has(data, "data_v1") {
		return nil, newErr(ErrTwitter, "invalid note id: %s", noteID)
	}
	return newCommunityNote(c, data), nil
}

// GetRetweeters lists the users who retweeted the tweet.
func (t *Tweet) GetRetweeters(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	if t.client == nil {
		return nil, errTweetReadDetached
	}
	return t.client.GetRetweeters(ctx, t.ID, count, cursor)
}

// GetFavoriters lists the users who liked the tweet.
func (t *Tweet) GetFavoriters(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	if t.client == nil {
		return nil, errTweetReadDetached
	}
	return t.client.GetFavoriters(ctx, t.ID, count, cursor)
}

// GetSimilarTweets returns tweets similar to this one (X Premium only).
func (t *Tweet) GetSimilarTweets(ctx context.Context) ([]*Tweet, error) {
	if t.client == nil {
		return nil, errTweetReadDetached
	}
	return t.client.GetSimilarTweets(ctx, t.ID)
}

// Update re-fetches the tweet in place, conversation included.
func (t *Tweet) Update(ctx context.Context) error {
	if t.client == nil {
		return errTweetReadDetached
	}
	fresh, err := t.client.GetTweetByID(ctx, t.ID, "")
	if err != nil {
		return err
	}
	*t = *fresh
	return nil
}
