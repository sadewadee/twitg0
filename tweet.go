package twitg0

import (
	"regexp"
	"strconv"
	"time"
)

// Tweet is a post.
type Tweet struct {
	ID        string
	User      *User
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
	Media    []*Media

	Quote          *Tweet // the quoted tweet, when X ships it
	RetweetedTweet *Tweet
	Article        *Article
	Poll           *Poll
	Place          *Place
	CommunityNote  *TweetCommunityNote

	HasCard        bool
	ThumbnailTitle string
	ThumbnailURL   string

	// Filled by Client.GetTweetByID.
	Replies       *Result[*Tweet]
	ReplyTo       []*Tweet
	RelatedTweets []*Tweet
	Thread        []*Tweet
	// ConversationIDs lists every tweet id of the conversation module this
	// tweet arrived in, when X ships them (timelines).
	ConversationIDs []string

	// Raw is the payload the tweet was built from.
	Raw map[string]any `json:"-"`

	client *Client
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

// newTweet builds a Tweet from a GraphQL tweet result that has `legacy`.
func newTweet(c *Client, data map[string]any, user *User) *Tweet {
	legacy := getMap(data, "legacy")
	edit := getMap(data, "edit_control")
	t := &Tweet{
		client: c, Raw: data, User: user,
		ID:        getStr(data, "rest_id"),
		CreatedAt: getStr(legacy, "created_at"),
		Text:      getStr(legacy, "full_text"),
		Lang:      getStr(legacy, "lang"),
		// X keeps `source` on the result itself, not under `legacy` like
		// the v1.1 payload did.
		Source: firstNonEmpty(getStr(data, "source"), getStr(legacy, "source")),

		InReplyTo:                 getStr(legacy, "in_reply_to_status_id_str"),
		IsQuoteStatus:             getBool(legacy, "is_quote_status"),
		QuotedStatusID:            getStr(legacy, "quoted_status_id_str"),
		PossiblySensitive:         getBool(legacy, "possibly_sensitive"),
		PossiblySensitiveEditable: getBool(legacy, "possibly_sensitive_editable"),

		QuoteCount:    int(getInt(legacy, "quote_count")),
		ReplyCount:    int(getInt(legacy, "reply_count")),
		FavoriteCount: int(getInt(legacy, "favorite_count")),
		RetweetCount:  int(getInt(legacy, "retweet_count")),
		BookmarkCount: int(getInt(legacy, "bookmark_count")),
		Favorited:     getBool(legacy, "favorited"),
		Bookmarked:    getBool(legacy, "bookmarked"),

		ViewCountState: getStr(data, "views", "state"),

		EditTweetIDs:       getStrSlice(edit, "edit_tweet_ids"),
		EditableUntilMsecs: getInt(edit, "editable_until_msecs"),
		IsEditEligible:     getBool(edit, "is_edit_eligible"),
		EditsRemaining:     int(getInt(edit, "edits_remaining")),
		IsTranslatable:     getBool(data, "is_translatable"),
		HasCommunityNotes:  getBool(data, "has_birdwatch_notes"),
		HasCard:            has(data, "card"),
	}
	if n, ok := lookupInt(data, "views", "count"); ok {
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
	if q := getMap(data, "quoted_status_result"); len(q) > 0 {
		t.Quote = tweetFromData(c, q)
	}
	if rt := getMap(legacy, "retweeted_status_result"); len(rt) > 0 {
		t.RetweetedTweet = tweetFromData(c, rt)
	}

	// Long posts carry their real text and entities in note_tweet.
	note := getMap(data, "note_tweet", "note_tweet_results")
	entities := getMap(legacy, "entities")
	if len(note) > 0 {
		entities = getMap(note, "result", "entity_set")
	}
	for i := range getSlice(entities, "hashtags") {
		t.Hashtags = append(t.Hashtags, getStr(entities, "hashtags", i, "text"))
	}
	t.URLs = getSlice(entities, "urls")
	switch noteText, ok := dig(note, "result", "text").(string); {
	case ok:
		t.FullText = noteText
	case t.RetweetedTweet != nil:
		// A retweet's own text is hard-truncated; the untruncated wording
		// only exists on the retweeted tweet.
		t.FullText = t.RetweetedTweet.FullText
	default:
		t.FullText = t.Text
	}

	// `entities.media` carries only the first attachment and no video_info;
	// the complete set lives in `extended_entities`.
	mediaData := getSlice(legacy, "extended_entities", "media")
	if len(mediaData) == 0 {
		mediaData = getSlice(legacy, "entities", "media")
	}
	for _, m := range mediaData {
		if mm, ok := m.(map[string]any); ok {
			t.Media = append(t.Media, newMedia(c.sessionOrNil(), mm))
		}
	}

	if r := getMap(data, "article", "article_results", "result"); r != nil {
		t.Article = newArticle(r)
	}
	if has(data, "birdwatch_pivot", "note") {
		t.CommunityNote = &TweetCommunityNote{
			ID:   getStr(data, "birdwatch_pivot", "note", "rest_id"),
			Text: getStr(data, "birdwatch_pivot", "subtitle", "text"),
		}
	}
	if card := getMap(data, "card"); card != nil {
		bv := bindingValues(getMap(card, "legacy"))
		t.ThumbnailTitle = getStr(bv, "title", "string_value")
		t.ThumbnailURL = getStr(bv, "thumbnail_image_original", "image_value", "url")
		if len(getStr(card, "legacy", "name")) >= 4 && getStr(card, "legacy", "name")[:4] == "poll" {
			t.Poll = newPoll(c, card, t)
		}
	}
	if p := getMap(legacy, "place"); len(p) > 0 {
		t.Place = newPlace(c, p)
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

// tweetFromData builds the tweet carried by a timeline entry, a module item,
// an itemContent or a result wrapper; for a module entry that is the tweet
// of its first item that has one. It returns nil for tombstones and
// anything else that is not a complete tweet.
//
// The known paths are tried before a generic search: Go maps lose JSON key
// order, and a promoted tweet also carries
// promotedMetadata.advertiser_results.result, which a sorted-key search
// reaches before tweet_results - landing on the advertiser and dropping the
// tweet.
func tweetFromData(c *Client, data any) *Tweet {
	for _, path := range tweetResultPaths {
		if r := getMap(data, path...); r != nil {
			return tweetFromResult(c, r)
		}
	}
	for _, it := range getSlice(data, "content", "items") {
		if r := getMap(it, "item", "itemContent", "tweet_results", "result"); r != nil {
			return tweetFromResult(c, r)
		}
	}
	return tweetFromResult(c, findFirstMap(data, "result"))
}

func tweetFromResult(c *Client, td map[string]any) *Tweet {
	if td == nil || getStr(td, "__typename") == "TweetTombstone" {
		return nil
	}
	// TweetWithVisibilityResults nests the real tweet one level down.
	if inner := getMap(td, "tweet"); inner != nil {
		td = inner
	}
	userData := getMap(td, "core", "user_results", "result")
	if userData == nil || !has(td, "legacy") {
		return nil
	}
	return newTweet(c, td, newUser(c, userData))
}

// URL is the canonical URL of the tweet on x.com.
func (t *Tweet) URL() string {
	name := "i"
	if t.User != nil && t.User.ScreenName != "" {
		name = t.User.ScreenName
	}
	return "https://" + Domain + "/" + name + "/status/" + t.ID
}

// CreatedAtTime parses CreatedAt; the zero time when it is missing.
func (t *Tweet) CreatedAtTime() time.Time { return parseTime(t.CreatedAt) }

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
			out[getStr(bv, i, "key")] = dig(bv, i, "value")
		}
		return out
	}
	return nil
}

// buildTweetData reshapes a v1.1 tweet object into the GraphQL result shape
// newTweet reads.
func buildTweetData(raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw)+5)
	for k, v := range raw {
		out[k] = v
	}
	out["rest_id"] = firstNonEmpty(getStr(raw, "id_str"), getStr(raw, "id"))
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
	legacy["full_text"] = firstNonEmpty(getStr(raw, "full_text"), getStr(raw, "text"))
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
		ID:            getStr(data, "rest_id"),
		Title:         getStr(data, "title"),
		PreviewText:   getStr(data, "preview_text"),
		CoverImageURL: getStr(data, "cover_media", "media_info", "original_img_url"),
		PublishedAt:   getInt(data, "metadata", "first_published_at_secs"),
		ModifiedAt:    getInt(data, "lifecycle_state", "modified_at_secs"),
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

	client *Client
}

var pollChoicesRe = regexp.MustCompile(`poll(\d)choice`)

func newPoll(c *Client, card map[string]any, tweet *Tweet) *Poll {
	legacy := getMap(card, "legacy")
	bv := bindingValues(legacy)
	p := &Poll{
		client: c, Tweet: tweet,
		ID:                     getStr(card, "rest_id"),
		Name:                   getStr(legacy, "name"),
		DurationMinutes:        int(getInt(bv, "duration_minutes", "string_value")),
		EndDatetimeUTC:         getStr(bv, "end_datetime_utc", "string_value"),
		LastUpdatedDatetimeUTC: getStr(bv, "last_updated_datetime_utc", "string_value"),
		CountsAreFinal:         getBool(bv, "counts_are_final", "boolean_value"),
		SelectedChoice:         getStr(bv, "selected_choice", "string_value"),
	}
	if m := pollChoicesRe.FindStringSubmatch(p.Name); m != nil {
		n, _ := strconv.Atoi(m[1])
		for i := 1; i <= n; i++ {
			num := strconv.Itoa(i)
			p.Choices = append(p.Choices, PollChoice{
				Number: num,
				Label:  getStr(bv, "choice"+num+"_label", "string_value"),
				Count:  int(getInt(bv, "choice"+num+"_count", "string_value")),
			})
		}
	}
	return p
}

// Place is a geographical place.
type Place struct {
	ID              string
	Name            string
	FullName        string
	Country         string
	CountryCode     string // ISO 3166-1 alpha-2
	URL             string
	PlaceType       string
	Attributes      map[string]any
	BoundingBox     map[string]any
	Centroid        []float64 // longitude, latitude as X sends them
	ContainedWithin []*Place

	client *Client
}

func newPlace(c *Client, data map[string]any) *Place {
	p := &Place{
		client:      c,
		ID:          getStr(data, "id"),
		Name:        getStr(data, "name"),
		FullName:    getStr(data, "full_name"),
		Country:     getStr(data, "country"),
		CountryCode: getStr(data, "country_code"),
		URL:         getStr(data, "url"),
		PlaceType:   getStr(data, "place_type"),
		Attributes:  getMap(data, "attributes"),
		BoundingBox: getMap(data, "bounding_box"),
	}
	for i := range getSlice(data, "centroid") {
		f, _ := strconv.ParseFloat(getStr(data, "centroid", i), 64)
		p.Centroid = append(p.Centroid, f)
	}
	for _, in := range getSlice(data, "contained_within") {
		if m, ok := in.(map[string]any); ok {
			p.ContainedWithin = append(p.ContainedWithin, newPlace(c, m))
		}
	}
	return p
}
