package tweets

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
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

// CreateTweetOptions are the optional parts of Create; the zero value
// (or nil) posts plain text.
type CreateTweetOptions struct {
	// MediaIDs are ids returned by media.Upload.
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
	// (Premium only). Any non-nil value - an empty list included - implies
	// IsNoteTweet.
	RichtextOptions []map[string]any
	// EditTweetID is the id of the tweet this one replaces (Premium only).
	EditTweetID string
}

// tweetWriteMutation sends a GraphQL mutation whose response carries nothing
// the caller needs. Any 200 answer is a success, as it is in twifork: X also
// answers 200 with an `errors` array ("already liked", "already retweeted")
// when the mutation changed nothing, and that is not reported as an error.
func tweetWriteMutation(ctx context.Context, c *twitg0.Client, endpoint string, variables core.Vars) error {
	_, _, err := core.From(c).GQLPost(ctx, endpoint, variables, nil, nil)
	return err
}

// Create posts a tweet. It fails with ErrDuplicateTweet when X rejects
// the text as a duplicate and with ErrCouldNotTweet for any other refusal.
//
// The tweet is nil, with a nil error, when X accepted the request but
// answered with a result that is not a readable tweet (no author or no
// legacy block). The post went through in that case, so it must not be
// retried as if it had failed.
func Create(ctx context.Context, c *twitg0.Client, text string, opts *CreateTweetOptions) (*Tweet, error) {
	var o CreateTweetOptions
	if opts != nil {
		o = *opts
	}
	media := make([]core.Vars, 0, len(o.MediaIDs))
	for _, id := range o.MediaIDs {
		media = append(media, core.Vars{"media_id": id, "tagged_users": []any{}})
	}
	v := core.Vars{
		"tweet_text":              text,
		"dark_request":            false,
		"media":                   core.Vars{"media_entities": media, "possibly_sensitive": false},
		"semantic_annotation_ids": []any{},
	}
	if o.PollURI != "" {
		v["card_uri"] = o.PollURI
	}
	if o.ReplyTo != "" {
		v["reply"] = core.Vars{"in_reply_to_tweet_id": o.ReplyTo, "exclude_reply_user_ids": []any{}}
	}
	if o.ConversationControl != "" {
		mode, ok := tweetWriteConversationModes[ConversationControl(strings.ToLower(string(o.ConversationControl)))]
		if !ok {
			return nil, fmt.Errorf("twitg0: unknown conversation control %q", o.ConversationControl)
		}
		v["conversation_control"] = core.Vars{"mode": mode}
	}
	if o.AttachmentURL != "" {
		v["attachment_url"] = o.AttachmentURL
	}
	if o.CommunityID != "" {
		v["semantic_annotation_ids"] = []any{core.Vars{"entity_id": o.CommunityID, "group_id": "8", "domain_id": "31"}}
		v["broadcast"] = o.ShareWithFollowers
	}
	note := o.IsNoteTweet
	if o.RichtextOptions != nil {
		note = true
		v["richtext_options"] = core.Vars{"richtext_tags": o.RichtextOptions}
	}
	if o.EditTweetID != "" {
		v["edit_options"] = core.Vars{"previous_tweet_id": o.EditTweetID}
	}

	endpoint, feats, root := api.GQLCreateTweet, api.Features, "create_tweet"
	if note {
		endpoint, feats, root = api.GQLCreateNoteTweet, api.NoteTweetFeatures, "notetweet_create"
	}
	resp, _, err := core.From(c).GQLPost(ctx, endpoint, v, feats, nil)
	if err != nil {
		return nil, err
	}
	if errs := jsonx.FatalErrors(resp, "tweet_results"); errs != nil {
		return nil, core.BodyError(errs, twitg0.ErrCouldNotTweet, "")
	}
	results, ok := jsonx.Map(resp, "data", root)["tweet_results"]
	if !ok {
		return nil, core.NewErr(twitg0.ErrCouldNotTweet, "X answered without tweet results")
	}
	return FromData(c, results), nil
}

// CreateScheduled schedules a tweet to be posted at the given time and
// returns the id of the scheduled tweet. mediaIDs may be nil, which is sent
// as null the way twifork sends its None.
func CreateScheduled(ctx context.Context, c *twitg0.Client, at time.Time, text string, mediaIDs []string) (string, error) {
	v := core.Vars{
		"post_tweet_request": core.Vars{
			"auto_populate_reply_metadata": false,
			"status":                       text,
			"exclude_reply_user_ids":       []any{},
			"media_ids":                    mediaIDs,
		},
		"execute_at": at.Unix(),
	}
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLCreateScheduledTweet, v, nil, nil)
	if err != nil {
		return "", err
	}
	if errs := jsonx.FatalErrors(resp, "tweet"); errs != nil {
		return "", core.BodyError(errs, twitg0.ErrCouldNotTweet, "")
	}
	id := jsonx.Str(resp, "data", "tweet", "rest_id")
	if id == "" {
		return "", core.NewErr(twitg0.ErrCouldNotTweet, "X answered without a scheduled tweet id")
	}
	return id, nil
}

// Delete deletes one of the account's own tweets.
func Delete(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLDeleteTweet, core.Vars{"tweet_id": tweetID, "dark_request": false})
}

// GetScheduled lists the tweets waiting to be posted.
func GetScheduled(ctx context.Context, c *twitg0.Client) ([]*ScheduledTweet, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLFetchScheduledTweets, core.Vars{"ascending": true}, nil, nil)
	if err != nil {
		return nil, err
	}
	var out []*ScheduledTweet
	for _, item := range jsonx.FindFirstSlice(resp, "scheduled_tweet_list") {
		if data, ok := item.(map[string]any); ok {
			out = append(out, newScheduledTweet(c, data))
		}
	}
	return out, nil
}

// DeleteScheduled cancels a scheduled tweet.
func DeleteScheduled(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLDeleteScheduledTweet, core.Vars{"scheduled_tweet_id": tweetID})
}

// Favorite likes a tweet.
func Favorite(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLFavoriteTweet, core.Vars{"tweet_id": tweetID})
}

// Unfavorite removes the like from a tweet.
func Unfavorite(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLUnfavoriteTweet, core.Vars{"tweet_id": tweetID})
}

// Retweet retweets a tweet. Passing a retweet's own id works, but X resolves
// it to the tweet being retweeted, so what appears on the timeline is a
// retweet of that original. Undo it with the id of the original tweet - see
// DeleteRetweet.
func Retweet(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLCreateRetweet, core.Vars{"tweet_id": tweetID, "dark_request": false})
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
func DeleteRetweet(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWriteMutation(ctx, c, api.GQLDeleteRetweet, core.Vars{"source_tweet_id": tweetID, "dark_request": false})
}

// tweetWritePin posts to one of the legacy pin endpoints. They take the
// tweet id under `id` (not `tweet_id`) and answer error 38 otherwise.
func tweetWritePin(ctx context.Context, c *twitg0.Client, endpoint, tweetID string) error {
	_, _, err := core.From(c).Post(ctx, endpoint, &core.Call{Header: core.From(c).FormHeaders(), Form: url.Values{"id": {tweetID}}})
	return err
}

// Pin pins a tweet to the account's profile. A profile holds a single
// pinned tweet, so this replaces the current pin. Only the account's own
// tweets can be pinned; for anything else X answers ErrNotFound.
func Pin(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWritePin(ctx, c, api.V11PinTweet, tweetID)
}

// Unpin removes the pinned tweet from the account's profile. Passing a
// tweet that is not the pinned one succeeds without changing anything.
// Deleting a pinned tweet leaves its id in User.PinnedTweetIDs; unpinning
// that id clears it.
func Unpin(ctx context.Context, c *twitg0.Client, tweetID string) error {
	return tweetWritePin(ctx, c, api.V11UnpinTweet, tweetID)
}

// CreatePoll creates a poll card and returns its card URI, to be passed as
// CreateTweetOptions.PollURI. X accepts 2 to 4 choices; the number is not
// checked here, any other is sent as is and refused by X.
func CreatePoll(ctx context.Context, c *twitg0.Client, choices []string, durationMinutes int) (string, error) {
	card := core.Vars{
		"twitter:card":                  "poll" + strconv.Itoa(len(choices)) + "choice_text_only",
		"twitter:api:api:endpoint":      "1",
		"twitter:long:duration_minutes": durationMinutes,
	}
	for i, choice := range choices {
		card["twitter:string:choice"+strconv.Itoa(i+1)+"_label"] = choice
	}
	resp, _, err := core.From(c).Post(ctx, api.V11CreateCard, &core.Call{Header: core.From(c).FormHeaders(), Form: url.Values{"card_data": {core.MustJSON(card)}}})
	if err != nil {
		return "", err
	}
	uri := jsonx.Str(resp, "card_uri")
	if uri == "" {
		return "", core.NewErr(twitg0.ErrTwitter, "X answered without a card uri")
	}
	return uri, nil
}

// Vote votes on a poll and returns the updated poll. selectedChoice is the
// number of the choice ("1", "2", ...), cardURI and cardName are the poll's
// ID and Name, tweetID is the tweet carrying the poll. Poll.Vote fills all
// of that in.
func Vote(ctx context.Context, c *twitg0.Client, selectedChoice, cardURI, tweetID, cardName string) (*Poll, error) {
	form := url.Values{
		"twitter:string:card_uri":           {cardURI},
		"twitter:long:original_tweet_id":    {tweetID},
		"twitter:string:response_card_name": {cardName},
		"twitter:string:cards_platform":     {"Web-12"},
		"twitter:string:selected_choice":    {selectedChoice},
	}
	resp, _, err := core.From(c).Post(ctx, api.V11Vote, &core.Call{Header: core.From(c).FormHeaders(), Form: form})
	if err != nil {
		return nil, err
	}
	card := jsonx.Map(resp, "card")
	if card == nil {
		return nil, core.NewErr(twitg0.ErrTwitter, "X answered the vote without a card")
	}
	return newPoll(c, map[string]any{"rest_id": jsonx.Str(card, "url"), "legacy": card}, nil), nil
}

// Vote votes on the poll and returns the updated poll. choice is the label
// of a choice or its number ("1", "2", ...): X only accepts the number, so
// a label is translated.
//
// The returned poll is built from the vote response alone and, as in
// twifork, has no Tweet: keep voting through the original poll or Vote.
func (p *Poll) Vote(ctx context.Context, choice string) (*Poll, error) {
	if p.client == nil {
		return nil, twitg0.ErrDetached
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
	return Vote(ctx, p.client, choice, p.ID, p.Tweet.ID, p.Name)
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

	client *twitg0.Client
}

func newScheduledTweet(c *twitg0.Client, data map[string]any) *ScheduledTweet {
	st := &ScheduledTweet{
		client: c, Raw: data,
		ID:        jsonx.Str(data, "rest_id"),
		ExecuteAt: jsonx.Int(data, "scheduling_info", "execute_at"),
		State:     jsonx.Str(data, "scheduling_info", "state"),
		Type:      jsonx.Str(data, "tweet_create_request", "type"),
		Text:      jsonx.Str(data, "tweet_create_request", "status"),
	}
	for _, m := range jsonx.Slice(data, "media_entities") {
		if info := jsonx.Map(m, "media_info"); info != nil {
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
		return twitg0.ErrDetached
	}
	return DeleteScheduled(ctx, s.client, s.ID)
}

func (s *ScheduledTweet) String() string { return `<ScheduledTweet id="` + s.ID + `">` }

// tweetWrite runs one of the Client's by-id mutations on the tweet.
func (t *Tweet) tweetWrite(ctx context.Context, do func(context.Context, *twitg0.Client, string) error, id string) error {
	if t.client == nil {
		return twitg0.ErrDetached
	}
	return do(ctx, t.client, id)
}

// Delete deletes the tweet.
func (t *Tweet) Delete(ctx context.Context) error {
	return t.tweetWrite(ctx, Delete, t.ID)
}

// Favorite likes the tweet.
func (t *Tweet) Favorite(ctx context.Context) error {
	return t.tweetWrite(ctx, Favorite, t.ID)
}

// Unfavorite removes the like from the tweet.
func (t *Tweet) Unfavorite(ctx context.Context) error {
	return t.tweetWrite(ctx, Unfavorite, t.ID)
}

// Retweet retweets the tweet.
func (t *Tweet) Retweet(ctx context.Context) error {
	return t.tweetWrite(ctx, Retweet, t.ID)
}

// DeleteRetweet undoes the retweet, passing the tweet's own id as twifork
// does (see DeleteRetweet for which id X honours).
func (t *Tweet) DeleteRetweet(ctx context.Context) error {
	return t.tweetWrite(ctx, DeleteRetweet, t.ID)
}

// Pin pins the tweet to the account's profile.
func (t *Tweet) Pin(ctx context.Context) error {
	return t.tweetWrite(ctx, Pin, t.ID)
}

// Unpin removes the tweet from the account's profile.
func (t *Tweet) Unpin(ctx context.Context) error {
	return t.tweetWrite(ctx, Unpin, t.ID)
}

// Reply posts a reply to the tweet; opts.ReplyTo is set for you.
func (t *Tweet) Reply(ctx context.Context, text string, opts *CreateTweetOptions) (*Tweet, error) {
	if t.client == nil {
		return nil, twitg0.ErrDetached
	}
	var o CreateTweetOptions
	if opts != nil {
		o = *opts
	}
	o.ReplyTo = t.ID
	return Create(ctx, t.client, text, &o)
}
