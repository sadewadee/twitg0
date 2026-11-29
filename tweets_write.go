package twitg0

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ConversationControl limits who may reply to a tweet.
type ConversationControl string

const (
	ConversationFollowers ConversationControl = "followers" // X mode "Community"
	ConversationVerified  ConversationControl = "verified"  // X mode "Verified"
	ConversationMentioned ConversationControl = "mentioned" // X mode "ByInvitation"
)

var tweetWriteConversationModes = map[ConversationControl]string{
	ConversationFollowers: "Community",
	ConversationVerified:  "Verified",
	ConversationMentioned: "ByInvitation",
}

var errTweetWriteDetached = errors.New("twitg0: this object is not attached to a client")

// CreateTweetOptions are the optional parts of CreateTweet; the zero value
// (or nil) posts plain text.
type CreateTweetOptions struct {
	// MediaIDs are ids returned by UploadMedia.
	MediaIDs []string
	// PollURI is a card URI returned by CreatePoll.
	PollURI string
	// ReplyTo is the id of the tweet to reply to.
	ReplyTo string
	// ConversationControl limits who may reply.
	ConversationControl ConversationControl
	// AttachmentURL is the URL of a tweet to quote.
	AttachmentURL string
	// CommunityID posts into a community; ShareWithFollowers also shows the
	// post to the account's followers.
	CommunityID        string
	ShareWithFollowers bool
	// IsNoteTweet allows more than 280 characters (Premium only).
	IsNoteTweet bool
	// RichtextOptions are the rich text tags decorating a note tweet
	// (Premium only). A non-empty value implies IsNoteTweet.
	RichtextOptions []map[string]any
	// EditTweetID is the id of the tweet this one replaces (Premium only).
	EditTweetID string
}

// tweetWriteError turns the fatal errors of a GraphQL mutation into an
// error: a recognised code first (duplicate tweet, invalid media), else kind
// with X's own message leading - e.g. "You've hit the daily limit" - instead
// of the whole GraphQL error object.
func tweetWriteError(errs []any, kind error) error {
	if err := errorFromBody(errs); err != nil {
		return err
	}
	first := getMap(errs, 0)
	code := int(getInt(first, "code"))
	if code == 0 {
		code = int(getInt(first, "extensions", "code"))
	}
	return &APIError{Kind: kind, Code: code, Message: firstNonEmpty(getStr(first, "message"), mustJSON(first))}
}

// tweetWriteMutation sends a GraphQL mutation whose response carries nothing
// the caller needs. X answers 200 with an `errors` array and empty data when
// it refuses one (already liked, already retweeted, ...); that is the only
// sign of the failure, so it is returned as an error.
func (c *Client) tweetWriteMutation(ctx context.Context, endpoint string, variables vars) error {
	resp, _, err := c.gqlPost(ctx, endpoint, variables, nil, nil)
	if err != nil {
		return err
	}
	if errs := fatalErrors(resp, ""); errs != nil {
		return tweetWriteError(errs, ErrTwitter)
	}
	return nil
}

// CreateTweet posts a tweet. It fails with ErrDuplicateTweet when X rejects
// the text as a duplicate and with ErrCouldNotTweet for any other refusal.
func (c *Client) CreateTweet(ctx context.Context, text string, opts *CreateTweetOptions) (*Tweet, error) {
	var o CreateTweetOptions
	if opts != nil {
		o = *opts
	}
	media := make([]vars, 0, len(o.MediaIDs))
	for _, id := range o.MediaIDs {
		media = append(media, vars{"media_id": id, "tagged_users": []any{}})
	}
	v := vars{
		"tweet_text":              text,
		"dark_request":            false,
		"media":                   vars{"media_entities": media, "possibly_sensitive": false},
		"semantic_annotation_ids": []any{},
	}
	if o.PollURI != "" {
		v["card_uri"] = o.PollURI
	}
	if o.ReplyTo != "" {
		v["reply"] = vars{"in_reply_to_tweet_id": o.ReplyTo, "exclude_reply_user_ids": []any{}}
	}
	if o.ConversationControl != "" {
		mode, ok := tweetWriteConversationModes[ConversationControl(strings.ToLower(string(o.ConversationControl)))]
		if !ok {
			return nil, fmt.Errorf("twitg0: unknown conversation control %q", o.ConversationControl)
		}
		v["conversation_control"] = vars{"mode": mode}
	}
	if o.AttachmentURL != "" {
		v["attachment_url"] = o.AttachmentURL
	}
	if o.CommunityID != "" {
		v["semantic_annotation_ids"] = []any{vars{"entity_id": o.CommunityID, "group_id": "8", "domain_id": "31"}}
		v["broadcast"] = o.ShareWithFollowers
	}
	note := o.IsNoteTweet
	if len(o.RichtextOptions) > 0 {
		note = true
		v["richtext_options"] = vars{"richtext_tags": o.RichtextOptions}
	}
	if o.EditTweetID != "" {
		v["edit_options"] = vars{"previous_tweet_id": o.EditTweetID}
	}

	endpoint, feats, root := gqlCreateTweet, features, "create_tweet"
	if note {
		endpoint, feats, root = gqlCreateNoteTweet, noteTweetFeatures, "notetweet_create"
	}
	resp, _, err := c.gqlPost(ctx, endpoint, v, feats, nil)
	if err != nil {
		return nil, err
	}
	if errs := fatalErrors(resp, "tweet_results"); errs != nil {
		return nil, tweetWriteError(errs, ErrCouldNotTweet)
	}
	t := tweetFromData(c, getMap(resp, "data", root, "tweet_results"))
	if t == nil {
		return nil, newErr(ErrCouldNotTweet, "X answered without a tweet")
	}
	return t, nil
}

// CreateScheduledTweet schedules a tweet to be posted at the given time and
// returns the id of the scheduled tweet.
func (c *Client) CreateScheduledTweet(ctx context.Context, at time.Time, text string, mediaIDs []string) (string, error) {
	if mediaIDs == nil {
		mediaIDs = []string{}
	}
	v := vars{
		"post_tweet_request": vars{
			"auto_populate_reply_metadata": false,
			"status":                       text,
			"exclude_reply_user_ids":       []any{},
			"media_ids":                    mediaIDs,
		},
		"execute_at": at.Unix(),
	}
	resp, _, err := c.gqlPost(ctx, gqlCreateScheduledTweet, v, nil, nil)
	if err != nil {
		return "", err
	}
	if errs := fatalErrors(resp, "tweet"); errs != nil {
		return "", tweetWriteError(errs, ErrCouldNotTweet)
	}
	id := getStr(resp, "data", "tweet", "rest_id")
	if id == "" {
		return "", newErr(ErrCouldNotTweet, "X answered without a scheduled tweet id")
	}
	return id, nil
}

// DeleteTweet deletes one of the account's own tweets.
func (c *Client) DeleteTweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlDeleteTweet, vars{"tweet_id": tweetID, "dark_request": false})
}

// GetScheduledTweets lists the tweets waiting to be posted.
func (c *Client) GetScheduledTweets(ctx context.Context) ([]*ScheduledTweet, error) {
	resp, _, err := c.gqlGet(ctx, gqlFetchScheduledTweets, vars{"ascending": true}, nil, nil)
	if err != nil {
		return nil, err
	}
	var out []*ScheduledTweet
	for _, item := range findFirstSlice(resp, "scheduled_tweet_list") {
		if data, ok := item.(map[string]any); ok {
			out = append(out, newScheduledTweet(c, data))
		}
	}
	return out, nil
}

// DeleteScheduledTweet cancels a scheduled tweet.
func (c *Client) DeleteScheduledTweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlDeleteScheduledTweet, vars{"scheduled_tweet_id": tweetID})
}

// FavoriteTweet likes a tweet.
func (c *Client) FavoriteTweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlFavoriteTweet, vars{"tweet_id": tweetID})
}

// UnfavoriteTweet removes the like from a tweet.
func (c *Client) UnfavoriteTweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlUnfavoriteTweet, vars{"tweet_id": tweetID})
}

// Retweet retweets a tweet. Passing a retweet's own id works, but X resolves
// it to the tweet being retweeted, so what appears on the timeline is a
// retweet of that original. Undo it with the id of the original tweet - see
// DeleteRetweet.
func (c *Client) Retweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlCreateRetweet, vars{"tweet_id": tweetID, "dark_request": false})
}

// DeleteRetweet undoes a retweet. tweetID is the id of the original tweet -
// the one that was retweeted - not the id of the retweet itself.
//
// X answers 200 whether or not anything was removed and only echoes the id
// it was given, so a call that undid nothing looks exactly like one that
// worked. That bites with ids taken from a timeline: a retweet carries its
// own id, and passing that (or the id X reported when creating the retweet)
// silently does nothing. Use Tweet.RetweetedTweet.ID for a retweet, and
// re-read the timeline to be sure it is gone.
func (c *Client) DeleteRetweet(ctx context.Context, tweetID string) error {
	return c.tweetWriteMutation(ctx, gqlDeleteRetweet, vars{"source_tweet_id": tweetID, "dark_request": false})
}

// tweetWritePin posts to one of the legacy pin endpoints. They take the
// tweet id under `id` (not `tweet_id`) and answer error 38 otherwise.
func (c *Client) tweetWritePin(ctx context.Context, endpoint, tweetID string) error {
	_, _, err := c.post(ctx, endpoint, &call{Header: c.formHeaders(), Form: url.Values{"id": {tweetID}}})
	return err
}

// PinTweet pins a tweet to the account's profile. A profile holds a single
// pinned tweet, so this replaces the current pin. Only the account's own
// tweets can be pinned; for anything else X answers ErrNotFound.
func (c *Client) PinTweet(ctx context.Context, tweetID string) error {
	return c.tweetWritePin(ctx, v11PinTweet, tweetID)
}

// UnpinTweet removes the pinned tweet from the account's profile. Passing a
// tweet that is not the pinned one succeeds without changing anything.
// Deleting a pinned tweet leaves its id in User.PinnedTweetIDs; unpinning
// that id clears it.
func (c *Client) UnpinTweet(ctx context.Context, tweetID string) error {
	return c.tweetWritePin(ctx, v11UnpinTweet, tweetID)
}

// CreatePoll creates a poll card with 2 to 4 choices and returns its card
// URI, to be passed as CreateTweetOptions.PollURI.
func (c *Client) CreatePoll(ctx context.Context, choices []string, durationMinutes int) (string, error) {
	if len(choices) < 2 || len(choices) > 4 {
		return "", fmt.Errorf("twitg0: a poll takes 2 to 4 choices, got %d", len(choices))
	}
	card := vars{
		"twitter:card":                  "poll" + strconv.Itoa(len(choices)) + "choice_text_only",
		"twitter:api:api:endpoint":      "1",
		"twitter:long:duration_minutes": durationMinutes,
	}
	for i, choice := range choices {
		card["twitter:string:choice"+strconv.Itoa(i+1)+"_label"] = choice
	}
	resp, _, err := c.post(ctx, v11CreateCard, &call{Header: c.formHeaders(), Form: url.Values{"card_data": {mustJSON(card)}}})
	if err != nil {
		return "", err
	}
	uri := getStr(resp, "card_uri")
	if uri == "" {
		return "", newErr(ErrTwitter, "X answered without a card uri")
	}
	return uri, nil
}

// Vote votes on a poll and returns the updated poll. selectedChoice is the
// number of the choice ("1", "2", ...), cardURI and cardName are the poll's
// ID and Name, tweetID is the tweet carrying the poll. Poll.Vote fills all
// of that in.
func (c *Client) Vote(ctx context.Context, selectedChoice, cardURI, tweetID, cardName string) (*Poll, error) {
	form := url.Values{
		"twitter:string:card_uri":           {cardURI},
		"twitter:long:original_tweet_id":    {tweetID},
		"twitter:string:response_card_name": {cardName},
		"twitter:string:cards_platform":     {"Web-12"},
		"twitter:string:selected_choice":    {selectedChoice},
	}
	resp, _, err := c.post(ctx, v11Vote, &call{Header: c.formHeaders(), Form: form})
	if err != nil {
		return nil, err
	}
	card := getMap(resp, "card")
	if card == nil {
		return nil, newErr(ErrTwitter, "X answered the vote without a card")
	}
	return newPoll(c, map[string]any{"rest_id": getStr(card, "url"), "legacy": card}, nil), nil
}

// Vote votes on the poll and returns the updated poll. choice is the label
// of a choice or its number ("1", "2", ...): X only accepts the number, so
// a label is translated.
func (p *Poll) Vote(ctx context.Context, choice string) (*Poll, error) {
	if p.client == nil {
		return nil, errTweetWriteDetached
	}
	if p.Tweet == nil {
		return nil, fmt.Errorf("twitg0: the poll is not attached to a tweet; use Client.Vote")
	}
	for _, ch := range p.Choices {
		if ch.Label == choice {
			choice = ch.Number
			break
		}
	}
	updated, err := p.client.Vote(ctx, choice, p.ID, p.Tweet.ID, p.Name)
	if err != nil {
		return nil, err
	}
	updated.Tweet = p.Tweet
	return updated, nil
}

// ScheduledTweet is a tweet waiting to be posted.
type ScheduledTweet struct {
	ID string
	// ExecuteAt is the posting time as X sends it; see ExecuteAtTime.
	ExecuteAt int64
	State     string
	Type      string
	Text      string
	// Media holds the media_info object of each attached media.
	Media []map[string]any

	// Raw is the payload the scheduled tweet was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newScheduledTweet(c *Client, data map[string]any) *ScheduledTweet {
	st := &ScheduledTweet{
		client: c, Raw: data,
		ID:        getStr(data, "rest_id"),
		ExecuteAt: getInt(data, "scheduling_info", "execute_at"),
		State:     getStr(data, "scheduling_info", "state"),
		Type:      getStr(data, "tweet_create_request", "type"),
		Text:      getStr(data, "tweet_create_request", "status"),
	}
	for _, m := range getSlice(data, "media_entities") {
		if info := getMap(m, "media_info"); info != nil {
			st.Media = append(st.Media, info)
		}
	}
	return st
}

// ExecuteAtTime is ExecuteAt as a time; the zero time when it is missing.
// It accepts both unix seconds and unix milliseconds.
func (s *ScheduledTweet) ExecuteAtTime() time.Time {
	switch {
	case s.ExecuteAt <= 0:
		return time.Time{}
	case s.ExecuteAt > 1e11: // seconds would put this past the year 5000
		return time.UnixMilli(s.ExecuteAt)
	}
	return time.Unix(s.ExecuteAt, 0)
}

// Delete cancels the scheduled tweet.
func (s *ScheduledTweet) Delete(ctx context.Context) error {
	if s.client == nil {
		return errTweetWriteDetached
	}
	return s.client.DeleteScheduledTweet(ctx, s.ID)
}

func (s *ScheduledTweet) String() string { return `<ScheduledTweet id="` + s.ID + `">` }

// tweetWrite runs one of the Client's by-id mutations on the tweet.
func (t *Tweet) tweetWrite(ctx context.Context, do func(*Client, context.Context, string) error, id string) error {
	if t.client == nil {
		return errTweetWriteDetached
	}
	return do(t.client, ctx, id)
}

// Delete deletes the tweet.
func (t *Tweet) Delete(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).DeleteTweet, t.ID)
}

// Favorite likes the tweet.
func (t *Tweet) Favorite(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).FavoriteTweet, t.ID)
}

// Unfavorite removes the like from the tweet.
func (t *Tweet) Unfavorite(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).UnfavoriteTweet, t.ID)
}

// Retweet retweets the tweet.
func (t *Tweet) Retweet(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).Retweet, t.ID)
}

// DeleteRetweet undoes the account's retweet of the tweet. When the tweet is
// itself a retweet, the id of the tweet it retweets is used: X silently
// ignores a retweet's own id (see Client.DeleteRetweet).
func (t *Tweet) DeleteRetweet(ctx context.Context) error {
	id := t.ID
	if t.RetweetedTweet != nil && t.RetweetedTweet.ID != "" {
		id = t.RetweetedTweet.ID
	}
	return t.tweetWrite(ctx, (*Client).DeleteRetweet, id)
}

// Pin pins the tweet to the account's profile.
func (t *Tweet) Pin(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).PinTweet, t.ID)
}

// Unpin removes the tweet from the account's profile.
func (t *Tweet) Unpin(ctx context.Context) error {
	return t.tweetWrite(ctx, (*Client).UnpinTweet, t.ID)
}

// Reply posts a reply to the tweet; opts.ReplyTo is set for you.
func (t *Tweet) Reply(ctx context.Context, text string, opts *CreateTweetOptions) (*Tweet, error) {
	if t.client == nil {
		return nil, errTweetWriteDetached
	}
	var o CreateTweetOptions
	if opts != nil {
		o = *opts
	}
	o.ReplyTo = t.ID
	return t.client.CreateTweet(ctx, text, &o)
}
