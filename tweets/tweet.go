package tweets

import (
	"html"
	"regexp"
	"strconv"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/geo"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/media"
	"github.com/sadewadee/twitg0/users"
)

// Tweet is a post.
type Tweet struct {
	ID        string
	User      *users.User
	CreatedAt string // raw timestamp; see CreatedAtTime
	// Text is the tweet text as X stores it. For a retweet that is the
	// "RT @user: ..." form truncated at 140 characters - see FullText.
	Text string
	// FullText is the complete wording: the note-tweet body for long posts,
	// the retweeted tweet's text for retweets, Text otherwise.
	FullText string
	Lang     string
	// Source is the raw anchor, e.g. `<a href="...">Twitter for iPhone</a>`.
	Source     string
	SourceName string // client name out of Source
	SourceURL  string // client URL out of Source

	InReplyTo                 string // id of the tweet this one replies to
	IsQuoteStatus             bool
	QuotedStatusID            string
	PossiblySensitive         bool
	PossiblySensitiveEditable bool

	QuoteCount    int
	ReplyCount    int
	FavoriteCount int
	RetweetCount  int
	BookmarkCount int
	Favorited     bool
	Bookmarked    bool

	// ViewCount is nil when X withheld the number; ViewCountState tells
	// which ("EnabledWithCount" vs "Enabled"). Whether the count is sent is
	// a property of the tweet, not of the endpoint.
	ViewCount      *int
	ViewCountState string

	EditTweetIDs       []string
	EditableUntilMsecs int64
	IsEditEligible     bool
	EditsRemaining     int
	IsTranslatable     bool
	HasCommunityNotes  bool

	Hashtags []string
	URLs     []any // URL entities
	Media    []*media.Media

	Quote          *Tweet // the quoted tweet, when X ships it
	RetweetedTweet *Tweet
	Article        *Article
	Poll           *Poll
	Place          *geo.Place
	CommunityNote  *TweetCommunityNote

	HasCard        bool
	ThumbnailTitle string
	ThumbnailURL   string

	// Filled by GetByID.
	Replies       *twitg0.Result[*Tweet]
	ReplyTo       []*Tweet
	RelatedTweets []*Tweet
	Thread        []*Tweet
	// ConversationIDs lists every tweet id of the conversation module this
	// tweet arrived in, when X ships them (timelines).
	ConversationIDs []string

	// Raw is the payload the tweet was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

// TweetCommunityNote is the note summary attached to a tweet.
type TweetCommunityNote struct {
	ID   string
	Text string
}

var (
	sourceNameRe = regexp.MustCompile(`>(.*?)</a>`)
	sourceURLRe  = regexp.MustCompile(`href=['"](.*?)['"]`)
)

// Parse builds a Tweet from a GraphQL tweet result that has `legacy`.
func Parse(c *twitg0.Client, data map[string]any, user *users.User) *Tweet {
	legacy := jsonx.Map(data, "legacy")
	edit := jsonx.Map(data, "edit_control")
	t := &Tweet{
		client: c, Raw: data, User: user,
		ID:        jsonx.Str(data, "rest_id"),
		CreatedAt: jsonx.Str(legacy, "created_at"),
		// X escapes &, < and > in tweet text as HTML entities; the text
		// is unescaped once here, Raw keeps what X sent.
		Text: html.UnescapeString(jsonx.Str(legacy, "full_text")),
		Lang: jsonx.Str(legacy, "lang"),
		// X keeps `source` on the result itself, not under `legacy` like
		// the v1.1 payload did.
		Source: jsonx.FirstNonEmpty(jsonx.Str(data, "source"), jsonx.Str(legacy, "source")),

		InReplyTo:                 jsonx.Str(legacy, "in_reply_to_status_id_str"),
		IsQuoteStatus:             jsonx.Bool(legacy, "is_quote_status"),
		QuotedStatusID:            jsonx.Str(legacy, "quoted_status_id_str"),
		PossiblySensitive:         jsonx.Bool(legacy, "possibly_sensitive"),
		PossiblySensitiveEditable: jsonx.Bool(legacy, "possibly_sensitive_editable"),

		QuoteCount:    int(jsonx.Int(legacy, "quote_count")),
		ReplyCount:    int(jsonx.Int(legacy, "reply_count")),
		FavoriteCount: int(jsonx.Int(legacy, "favorite_count")),
		RetweetCount:  int(jsonx.Int(legacy, "retweet_count")),
		BookmarkCount: int(jsonx.Int(legacy, "bookmark_count")),
		Favorited:     jsonx.Bool(legacy, "favorited"),
		Bookmarked:    jsonx.Bool(legacy, "bookmarked"),

		ViewCountState: jsonx.Str(data, "views", "state"),

		EditTweetIDs:       jsonx.Strs(edit, "edit_tweet_ids"),
		EditableUntilMsecs: jsonx.Int(edit, "editable_until_msecs"),
		IsEditEligible:     jsonx.Bool(edit, "is_edit_eligible"),
		EditsRemaining:     int(jsonx.Int(edit, "edits_remaining")),
		IsTranslatable:     jsonx.Bool(data, "is_translatable"),
		HasCommunityNotes:  jsonx.Bool(data, "has_birdwatch_notes"),
		HasCard:            jsonx.Has(data, "card"),
	}
	if n, ok := jsonx.LookupInt(data, "views", "count"); ok {
		v := int(n)
		t.ViewCount = &v
	}
	if t.Source != "" {
		t.SourceName = t.Source
		if m := sourceNameRe.FindStringSubmatch(t.Source); m != nil {
			t.SourceName = m[1]
		}
		if m := sourceURLRe.FindStringSubmatch(t.Source); m != nil {
			t.SourceURL = m[1]
		}
	}
	if q := jsonx.Map(data, "quoted_status_result"); len(q) > 0 {
		t.Quote = FromData(c, q)
	}
	if rt := jsonx.Map(legacy, "retweeted_status_result"); len(rt) > 0 {
		t.RetweetedTweet = FromData(c, rt)
	}

	// Long posts carry their real text and entities in note_tweet.
	note := jsonx.Map(data, "note_tweet", "note_tweet_results")
	entities := jsonx.Map(legacy, "entities")
	if len(note) > 0 {
		entities = jsonx.Map(note, "result", "entity_set")
	}
	for i := range jsonx.Slice(entities, "hashtags") {
		t.Hashtags = append(t.Hashtags, jsonx.Str(entities, "hashtags", i, "text"))
	}
	t.URLs = jsonx.Slice(entities, "urls")
	switch noteText, ok := jsonx.Dig(note, "result", "text").(string); {
	case ok:
		t.FullText = html.UnescapeString(noteText)
	case t.RetweetedTweet != nil:
		// A retweet's own text is hard-truncated; the untruncated wording
		// only exists on the retweeted tweet.
		t.FullText = t.RetweetedTweet.FullText
	default:
		t.FullText = t.Text
	}

	// `entities.media` carries only the first attachment and no video_info;
	// the complete set lives in `extended_entities`.
	mediaData := jsonx.Slice(legacy, "extended_entities", "media")
	if len(mediaData) == 0 {
		mediaData = jsonx.Slice(legacy, "entities", "media")
	}
	for _, m := range mediaData {
		if mm, ok := m.(map[string]any); ok {
			t.Media = append(t.Media, media.Parse(c, mm))
		}
	}

	if r := jsonx.Map(data, "article", "article_results", "result"); r != nil {
		t.Article = newArticle(r)
	}
	if jsonx.Has(data, "birdwatch_pivot", "note") {
		t.CommunityNote = &TweetCommunityNote{
			ID:   jsonx.Str(data, "birdwatch_pivot", "note", "rest_id"),
			Text: jsonx.Str(data, "birdwatch_pivot", "subtitle", "text"),
		}
	}
	if card := jsonx.Map(data, "card"); card != nil {
		bv := bindingValues(jsonx.Map(card, "legacy"))
		t.ThumbnailTitle = jsonx.Str(bv, "title", "string_value")
		t.ThumbnailURL = jsonx.Str(bv, "thumbnail_image_original", "image_value", "url")
		if len(jsonx.Str(card, "legacy", "name")) >= 4 && jsonx.Str(card, "legacy", "name")[:4] == "poll" {
			t.Poll = newPoll(c, card, t)
		}
	}
	if p := jsonx.Map(legacy, "place"); len(p) > 0 {
		t.Place = geo.Parse(c, p)
	}
	return t
}

// tweetResultPaths are the places a tweet result sits in, relative to a
// timeline entry, a module item, an itemContent or a bare wrapper.
var tweetResultPaths = [][]any{
	{"content", "itemContent", "tweet_results", "result"},
	{"item", "itemContent", "tweet_results", "result"},
	{"itemContent", "tweet_results", "result"},
	{"tweet_results", "result"},
	{"result"},
}

// FromData builds the tweet carried by a timeline entry, a module item,
// an itemContent or a result wrapper; for a module entry that is the tweet
// of its first item that has one. It returns nil for tombstones and
// anything else that is not a complete tweet.
//
// The known paths are tried before a generic search: Go maps lose JSON key
// order, and a promoted tweet also carries
// promotedMetadata.advertiser_results.result, which a sorted-key search
// reaches before tweet_results - landing on the advertiser and dropping the
// tweet.
func FromData(c *twitg0.Client, data any) *Tweet {
	for _, path := range tweetResultPaths {
		if r := jsonx.Map(data, path...); r != nil {
			return tweetFromResult(c, r)
		}
	}
	for _, it := range jsonx.Slice(data, "content", "items") {
		if r := jsonx.Map(it, "item", "itemContent", "tweet_results", "result"); r != nil {
			return tweetFromResult(c, r)
		}
	}
	return tweetFromResult(c, jsonx.FindFirstMap(data, "result"))
}

func tweetFromResult(c *twitg0.Client, td map[string]any) *Tweet {
	if td == nil || jsonx.Str(td, "__typename") == "TweetTombstone" {
		return nil
	}
	// TweetWithVisibilityResults nests the real tweet one level down.
	if inner := jsonx.Map(td, "tweet"); inner != nil {
		td = inner
	}
	userData := jsonx.Map(td, "core", "user_results", "result")
	if userData == nil || !jsonx.Has(td, "legacy") {
		return nil
	}
	return Parse(c, td, users.Parse(c, userData))
}

// URL is the canonical URL of the tweet on x.com.
func (t *Tweet) URL() string {
	name := "i"
	if t.User != nil && t.User.ScreenName != "" {
		name = t.User.ScreenName
	}
	return "https://" + api.Domain + "/" + name + "/status/" + t.ID
}

// CreatedAtTime parses CreatedAt; the zero time when it is missing.
func (t *Tweet) CreatedAtTime() time.Time { return jsonx.ParseTime(t.CreatedAt) }

func (t *Tweet) String() string { return `<Tweet id="` + t.ID + `">` }

// bindingValues normalises a card's binding_values (a list of {key, value}
// in GraphQL, an object in the caps API) to an object.
func bindingValues(cardLegacy map[string]any) map[string]any {
	switch bv := cardLegacy["binding_values"].(type) {
	case map[string]any:
		return bv
	case []any:
		out := make(map[string]any, len(bv))
		for i := range bv {
			out[jsonx.Str(bv, i, "key")] = jsonx.Dig(bv, i, "value")
		}
		return out
	}
	return nil
}

// buildTweetData reshapes a v1.1 tweet object into the GraphQL result shape
// Parse reads.
func buildTweetData(raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw)+5)
	for k, v := range raw {
		out[k] = v
	}
	out["rest_id"] = jsonx.FirstNonEmpty(jsonx.Str(raw, "id_str"), jsonx.Str(raw, "id"))
	out["is_translatable"] = nil
	out["views"] = map[string]any{}
	out["edit_control"] = map[string]any{}
	legacy := map[string]any{}
	for _, k := range []string{
		"created_at", "lang", "is_quote_status", "in_reply_to_status_id_str",
		"retweeted_status_result", "possibly_sensitive", "possibly_sensitive_editable",
		"quote_count", "entities", "reply_count", "favorite_count", "favorited", "retweet_count",
	} {
		legacy[k] = raw[k]
	}
	legacy["full_text"] = jsonx.FirstNonEmpty(jsonx.Str(raw, "full_text"), jsonx.Str(raw, "text"))
	out["legacy"] = legacy
	return out
}

// Article is a long-form article attached to a tweet. X ships only the
// title, the preview text and the cover image with the tweet - not the body.
type Article struct {
	ID            string
	Title         string
	PreviewText   string
	CoverImageURL string
	PublishedAt   int64          // unix seconds of first publication, 0 when unknown
	ModifiedAt    int64          // unix seconds of the last edit, 0 when unknown
	Raw           map[string]any `json:"-"`
}

func newArticle(data map[string]any) *Article {
	return &Article{
		Raw:           data,
		ID:            jsonx.Str(data, "rest_id"),
		Title:         jsonx.Str(data, "title"),
		PreviewText:   jsonx.Str(data, "preview_text"),
		CoverImageURL: jsonx.Str(data, "cover_media", "media_info", "original_img_url"),
		PublishedAt:   jsonx.Int(data, "metadata", "first_published_at_secs"),
		ModifiedAt:    jsonx.Int(data, "lifecycle_state", "modified_at_secs"),
	}
}

// PollChoice is one option of a poll.
type PollChoice struct {
	Number string // "1", "2", ... - what X expects when voting
	Label  string
	Count  int
}

// Poll is a poll card attached to a tweet.
type Poll struct {
	ID                     string
	Name                   string // card name, e.g. "poll2choice_text_only"
	Choices                []PollChoice
	DurationMinutes        int
	EndDatetimeUTC         string
	LastUpdatedDatetimeUTC string
	CountsAreFinal         bool
	SelectedChoice         string // number of the viewer's vote, "" when none
	Tweet                  *Tweet `json:"-"`

	client *twitg0.Client
}

var pollChoicesRe = regexp.MustCompile(`poll(\d)choice`)

func newPoll(c *twitg0.Client, card map[string]any, tweet *Tweet) *Poll {
	legacy := jsonx.Map(card, "legacy")
	bv := bindingValues(legacy)
	p := &Poll{
		client: c, Tweet: tweet,
		ID:                     jsonx.Str(card, "rest_id"),
		Name:                   jsonx.Str(legacy, "name"),
		DurationMinutes:        int(jsonx.Int(bv, "duration_minutes", "string_value")),
		EndDatetimeUTC:         jsonx.Str(bv, "end_datetime_utc", "string_value"),
		LastUpdatedDatetimeUTC: jsonx.Str(bv, "last_updated_datetime_utc", "string_value"),
		CountsAreFinal:         jsonx.Bool(bv, "counts_are_final", "boolean_value"),
		SelectedChoice:         jsonx.Str(bv, "selected_choice", "string_value"),
	}
	if m := pollChoicesRe.FindStringSubmatch(p.Name); m != nil {
		n, _ := strconv.Atoi(m[1])
		for i := 1; i <= n; i++ {
			num := strconv.Itoa(i)
			p.Choices = append(p.Choices, PollChoice{
				Number: num,
				Label:  jsonx.Str(bv, "choice"+num+"_label", "string_value"),
				Count:  int(jsonx.Int(bv, "choice"+num+"_count", "string_value")),
			})
		}
	}
	return p
}

// ParseV11 builds a Tweet from a v1.1 tweet object as X sends it; user is
// its author, when known.
func ParseV11(c *twitg0.Client, raw map[string]any, user *users.User) *Tweet {
	return Parse(c, buildTweetData(raw), user)
}
