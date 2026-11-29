package tweets

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/users"
)

// tweetReadDisplayType is the tweetDisplayType of an entry: its own, or for
// a conversation module that of the first item carrying one.
func tweetReadDisplayType(entry any) string {
	if d := jsonx.Str(entry, "content", "itemContent", "tweetDisplayType"); d != "" {
		return d
	}
	for _, it := range jsonx.Slice(entry, "content", "items") {
		if d := jsonx.Str(it, "item", "itemContent", "tweetDisplayType"); d != "" {
			return d
		}
	}
	return ""
}

// tweetReadTrailingCursor is the cursor of the last entry when that entry is
// a cursor at all. X serves it as either content.itemContent.value (legacy)
// or a flat content.value (TimelineTimelineCursor without the itemContent
// wrapper); the legacy place is read first.
func tweetReadTrailingCursor(entries []any) string {
	if !strings.HasPrefix(jsonx.Str(entries, -1, "entryId"), "cursor") {
		return ""
	}
	content := jsonx.Map(entries, -1, "content")
	if jsonx.Has(content, "itemContent", "value") {
		return jsonx.Str(content, "itemContent", "value")
	}
	return jsonx.Str(content, "value")
}

func tweetDetail(ctx context.Context, c *twitg0.Client, tweetID, cursor string) (any, error) {
	v := core.Vars{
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
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLTweetDetail, v, api.Features,
		core.Vars{"fieldToggles": core.Vars{"withAuxiliaryUserLabels": false}})
	return resp, err
}

// getMoreReplies fetches a further page of top-level replies to a tweet.
func getMoreReplies(ctx context.Context, c *twitg0.Client, tweetID, cursor string) (*twitg0.Result[*Tweet], error) {
	resp, err := tweetDetail(ctx, c, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	var tweets []*Tweet
	for _, entry := range entries {
		id := jsonx.Str(entry, "entryId")
		if strings.HasPrefix(id, "cursor") || strings.HasPrefix(id, "label") {
			continue
		}
		if t := FromData(c, entry); t != nil {
			tweets = append(tweets, t)
		}
	}
	return core.NewResult(tweets, 0, tweetReadTrailingCursor(entries), "", func(ctx context.Context, cur string) (*twitg0.Result[*Tweet], error) {
		return getMoreReplies(ctx, c, tweetID, cur)
	}), nil
}

// showMoreReplies expands a "show more replies" cursor inside one reply
// thread. X answers with the remaining items in one go, so there is no
// further page.
func showMoreReplies(ctx context.Context, c *twitg0.Client, tweetID, cursor string) (*twitg0.Result[*Tweet], error) {
	resp, err := tweetDetail(ctx, c, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	var tweets []*Tweet
	for _, item := range jsonx.FindFirstSlice(resp, "moduleItems") {
		if !strings.Contains(jsonx.Str(item, "entryId"), "tweet") {
			continue
		}
		if t := FromData(c, item); t != nil {
			tweets = append(tweets, t)
		}
	}
	return core.NewResult(tweets, 0, "", "", nil), nil
}

// GetByID fetches a tweet together with its conversation: ReplyTo holds
// the tweets above it, Replies the reply threads below it (each with its own
// Replies), RelatedTweets the "discover more" module and Thread the author's
// self-thread when the tweet heads one. Pass "" as cursor; a cursor resumes
// the conversation at a later position.
//
// It returns ErrTweetUnavailable when the tweet does not exist or is hidden
// from the account. A guest client gets the tweet alone, without replies.
func GetByID(ctx context.Context, c *twitg0.Client, tweetID, cursor string) (*Tweet, error) {
	if c.IsGuest() {
		return getForGuest(ctx, c, tweetID)
	}
	resp, err := tweetDetail(ctx, c, tweetID, cursor)
	if err != nil {
		return nil, err
	}
	if errs := jsonx.FatalErrors(resp, "entries"); len(errs) > 0 {
		return nil, core.NewErr(twitg0.ErrTweetUnavailable, "%s",
			jsonx.FirstNonEmpty(jsonx.Str(errs, 0, "message"), "the tweet is not available"))
	}

	entries := jsonx.FindFirstSlice(resp, "entries")
	var tweet *Tweet
	var replyTo, replies, related []*Tweet

	for _, entry := range entries {
		id := jsonx.Str(entry, "entryId")
		if strings.HasPrefix(id, "cursor") {
			continue
		}
		t := FromData(c, entry)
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
			items := jsonx.Slice(entry, "content", "items")
			for i := 1; i < len(items); i++ {
				itemID := jsonx.Str(items[i], "entryId")
				if strings.Contains(itemID, "tweetcomposer") {
					continue
				}
				if strings.Contains(itemID, "tweet") {
					r := FromData(c, items[i])
					if r == nil {
						continue
					}
					sub = append(sub, r)
				}
				if strings.Contains(itemID, "cursor") {
					showMore = jsonx.Str(items[i], "item", "itemContent", "value")
				}
			}
			t.Replies = core.NewResult(sub, 0, showMore, "", func(ctx context.Context, cur string) (*twitg0.Result[*Tweet], error) {
				return showMoreReplies(ctx, c, tweetID, cur)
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
		return nil, core.NewErr(twitg0.ErrTweetUnavailable, "no tweet with id %q is available", tweetID)
	}

	tweet.Replies = core.NewResult(replies, 0, tweetReadTrailingCursor(entries), "", func(ctx context.Context, cur string) (*twitg0.Result[*Tweet], error) {
		return getMoreReplies(ctx, c, tweetID, cur)
	})
	tweet.ReplyTo = replyTo
	tweet.RelatedTweets = related
	return tweet, nil
}

var tweetReadURLRe = regexp.MustCompile(`/status(?:es)?/(\d+)`)

// GetByURL fetches a tweet by its URL, e.g.
// https://x.com/user/status/1519480761749016577. Query strings, trailing
// paths such as /photo/1 and twitter.com / fxtwitter.com style hosts are all
// accepted.
func GetByURL(ctx context.Context, c *twitg0.Client, tweetURL string) (*Tweet, error) {
	m := tweetReadURLRe.FindStringSubmatch(tweetURL)
	if m == nil {
		return nil, fmt.Errorf("twitg0: not a tweet URL: %q", tweetURL)
	}
	return GetByID(ctx, c, m[1], "")
}

// GetThread returns a whole self-thread, oldest first, from any tweet inside
// it. A tweet that is not part of a thread comes back alone.
//
// No single call returns the full thread: asking about the head gives the
// continuation but not its ancestors, asking about the tail gives the
// ancestors but no continuation. This stitches ReplyTo, the tweet and Thread
// together and drops what anybody else wrote.
func GetThread(ctx context.Context, c *twitg0.Client, tweetID string) ([]*Tweet, error) {
	tweet, err := GetByID(ctx, c, tweetID, "")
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

// GetByIDs fetches several tweets in one request. The result has one
// entry per result X sends, in X's order; the entry of a tweet X does not
// hand out (deleted, protected, tombstoned) is nil, so check before use.
func GetByIDs(ctx context.Context, c *twitg0.Client, ids []string) ([]*Tweet, error) {
	if ids == nil {
		ids = []string{}
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLTweetResultsByRestIds, core.Vars{
		"tweetIds":               ids,
		"includePromotedContent": true,
		"withBirdwatchNotes":     true,
		"withVoice":              true,
		"withCommunity":          true,
	}, api.TweetResultsByRestIdsFeatures, nil)
	if err != nil {
		return nil, err
	}
	results := jsonx.Slice(resp, "data", "tweetResult")
	tweets := make([]*Tweet, 0, len(results))
	for _, r := range results {
		tweets = append(tweets, FromData(c, r))
	}
	return tweets, nil
}

// GetSimilar returns tweets similar to the given one (X Premium only).
func GetSimilar(ctx context.Context, c *twitg0.Client, tweetID string) ([]*Tweet, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLSimilarPosts, core.Vars{"tweet_id": tweetID}, api.SimilarPostsFeatures, nil)
	if err != nil {
		return nil, err
	}
	var tweets []*Tweet
	for _, item := range jsonx.FindFirstSlice(resp, "entries") {
		if !strings.HasPrefix(jsonx.Str(item, "entryId"), "tweet") {
			continue
		}
		if t := FromData(c, item); t != nil {
			tweets = append(tweets, t)
		}
	}
	return tweets, nil
}

// tweetEngagements lists the users behind one kind of engagement with a
// tweet; endpoint picks which (retweeters, favoriters).
func tweetEngagements(ctx context.Context, c *twitg0.Client, endpoint, tweetID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	count = core.CountOr(count, 40)
	v := core.Vars{"tweetId": tweetID, "count": count, "includePromotedContent": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, api.Features, nil)
	if err != nil {
		return nil, err
	}
	items := jsonx.FindFirstSlice(resp, "entries")
	if len(items) == 0 {
		return core.EmptyResult[*users.User](), nil
	}
	var usersList []*users.User
	for _, item := range items {
		if !strings.HasPrefix(jsonx.Str(item, "entryId"), "user") {
			continue
		}
		data := jsonx.Map(item, "content", "itemContent", "user_results", "result")
		if data == nil {
			data = jsonx.FindFirstMap(item, "result")
		}
		if data != nil {
			usersList = append(usersList, users.Parse(c, data))
		}
	}
	return core.NewResult(usersList, count, jsonx.LastCursor(items), jsonx.CursorAt(items, -2), func(ctx context.Context, cur string) (*twitg0.Result[*users.User], error) {
		return tweetEngagements(ctx, c, endpoint, tweetID, count, cur)
	}), nil
}

// GetRetweeters lists the users who retweeted a tweet; a count of 0 asks
// for 40.
func GetRetweeters(ctx context.Context, c *twitg0.Client, tweetID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return tweetEngagements(ctx, c, api.GQLRetweeters, tweetID, count, cursor)
}

// GetFavoriters lists the users who liked a tweet; a count of 0 asks for
// 40.
func GetFavoriters(ctx context.Context, c *twitg0.Client, tweetID string, count int, cursor string) (*twitg0.Result[*users.User], error) {
	return tweetEngagements(ctx, c, api.GQLFavoriters, tweetID, count, cursor)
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

	client *twitg0.Client
}

func newCommunityNote(c *twitg0.Client, data map[string]any) *CommunityNote {
	v1 := jsonx.Map(data, "data_v1")
	return &CommunityNote{
		client: c, Raw: data,
		ID:                 jsonx.Str(data, "rest_id"),
		Text:               jsonx.Str(v1, "summary", "text"),
		MisleadingTags:     jsonx.Strs(v1, "misleading_tags"),
		TrustworthySources: jsonx.Bool(v1, "trustworthy_sources"),
		HelpfulTags:        jsonx.Strs(data, "helpful_tags"),
		CreatedAt:          jsonx.Int(data, "created_at"),
		CanAppeal:          jsonx.Bool(data, "can_appeal"),
		AppealStatus:       jsonx.Str(data, "appeal_status"),
		IsMediaNote:        jsonx.Bool(data, "is_media_note"),
		MediaNoteMatches:   jsonx.Str(data, "media_note_matches"),
		BirdwatchProfile:   jsonx.Map(data, "birdwatch_profile"),
		TweetID:            jsonx.Str(data, "tweet_results", "result", "rest_id"),
	}
}

func (n *CommunityNote) String() string { return `<CommunityNote id="` + n.ID + `">` }

// Update re-fetches the note in place.
func (n *CommunityNote) Update(ctx context.Context) error {
	if n.client == nil {
		return twitg0.ErrDetached
	}
	fresh, err := GetCommunityNote(ctx, n.client, n.ID)
	if err != nil {
		return err
	}
	*n = *fresh
	return nil
}

// GetCommunityNote fetches a community note by id. It returns ErrNotFound
// when there is no such note and ErrTwitter when the id is not a note id.
func GetCommunityNote(ctx context.Context, c *twitg0.Client, noteID string) (*CommunityNote, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLFetchCommunityNote, core.Vars{"note_id": noteID}, api.CommunityNoteFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp, "data", "birdwatch_note_by_rest_id")
	if data == nil {
		return nil, core.NewErr(twitg0.ErrNotFound, "no community note with id %q", noteID)
	}
	if !jsonx.Has(data, "data_v1") {
		return nil, core.NewErr(twitg0.ErrTwitter, "invalid note id: %s", noteID)
	}
	return newCommunityNote(c, data), nil
}

// GetRetweeters lists the users who retweeted the tweet; count defaults to 40.
func (t *Tweet) GetRetweeters(ctx context.Context, count int, cursor string) (*twitg0.Result[*users.User], error) {
	if t.client == nil {
		return nil, twitg0.ErrDetached
	}
	return GetRetweeters(ctx, t.client, t.ID, core.CountOr(count, 40), cursor)
}

// GetFavoriters lists the users who liked the tweet; count defaults to 40.
func (t *Tweet) GetFavoriters(ctx context.Context, count int, cursor string) (*twitg0.Result[*users.User], error) {
	if t.client == nil {
		return nil, twitg0.ErrDetached
	}
	return GetFavoriters(ctx, t.client, t.ID, core.CountOr(count, 40), cursor)
}

// GetSimilar returns tweets similar to this one (X Premium only).
func (t *Tweet) GetSimilarTweets(ctx context.Context) ([]*Tweet, error) {
	if t.client == nil {
		return nil, twitg0.ErrDetached
	}
	return GetSimilar(ctx, t.client, t.ID)
}

// Update re-fetches the tweet in place, conversation included.
func (t *Tweet) Update(ctx context.Context) error {
	if t.client == nil {
		return twitg0.ErrDetached
	}
	fresh, err := GetByID(ctx, t.client, t.ID, "")
	if err != nil {
		return err
	}
	*t = *fresh
	return nil
}

// getForGuest fetches a single tweet the way the logged-out web app does:
// guests may not read TweetDetail.
func getForGuest(ctx context.Context, c *twitg0.Client, tweetID string) (*Tweet, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLTweetResultByRestId,
		core.Vars{"tweetId": tweetID, "withCommunity": false, "includePromotedContent": false, "withVoice": false},
		api.TweetResultByRestIdFeatures,
		core.Vars{"fieldToggles": core.Vars{"withArticleRichContentState": true, "withArticlePlainText": false, "withGrokAnalyze": false}})
	if err != nil {
		return nil, err
	}
	t := FromData(c, resp)
	if t == nil {
		return nil, core.NewErr(twitg0.ErrTweetUnavailable, "tweet %s is not available", tweetID)
	}
	return t, nil
}
