package users

import (
	"regexp"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// User is an X account.
type User struct {
	ID                       string
	CreatedAt                string // raw timestamp; see CreatedAtTime
	Name                     string
	ScreenName               string
	ProfileImageURL          string
	ProfileBannerURL         string
	URL                      string
	Location                 string
	Description              string
	DescriptionURLs          []any // URL entities found in the description
	URLs                     []any // URL entities of the profile link
	PinnedTweetIDs           []string
	IsBlueVerified           bool
	Verified                 bool
	VerifiedType             string // e.g. "Business"; organisations have Verified=false
	ParodyCommentaryFanLabel string // "" when the account carries no label
	AutomatedLabel           string // affiliate label description, e.g. "Automated"
	IsAutomated              bool
	AutomatedBy              string // operator screen name of a labelled bot
	NotificationsEnabled     bool
	PossiblySensitive        bool
	CanDM                    bool
	CanMediaTag              bool
	WantRetweets             bool
	DefaultProfile           bool
	DefaultProfileImage      bool
	HasCustomTimelines       bool
	FollowersCount           int
	FastFollowersCount       int
	NormalFollowersCount     int
	FollowingCount           int
	FavouritesCount          int
	ListedCount              int
	MediaCount               int
	StatusesCount            int
	IsTranslator             bool
	TranslatorType           string
	ProfileInterstitialType  string
	WithheldInCountries      []string
	Protected                bool

	// The viewer's relationship with this account.
	Following     bool
	FollowedBy    bool
	Blocking      bool
	BlockedBy     bool
	Muting        bool
	LiveFollowing bool

	// Raw is the payload the user was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

var automatedByRe = regexp.MustCompile(`Automated by @(\w+)`)

// Parse builds a User from a GraphQL user result (or a v1.1 payload run
// through buildUserData). X moved most profile fields out of `legacy` into
// typed sub-objects; those are read first with a legacy fallback.
func Parse(c *twitg0.Client, data map[string]any) *User {
	legacy := jsonx.Map(data, "legacy")
	relCounts := jsonx.Map(data, "relationship_counts")
	tweetCounts := jsonx.Map(data, "tweet_counts")
	rel := jsonx.Map(data, "relationship_perspectives")
	label := jsonx.Map(data, "affiliates_highlighted_label", "label")

	str := func(sub, key, legacyKey string) string {
		return jsonx.FirstNonEmpty(jsonx.Str(data, sub, key), jsonx.Str(legacy, legacyKey))
	}
	// Python's dict.get(key, fallback): the typed object wins whenever the
	// key is present, even when false / zero.
	boolean := func(m map[string]any, key, legacyKey string) bool {
		if jsonx.Has(m, key) {
			return jsonx.Bool(m, key)
		}
		return jsonx.Bool(legacy, legacyKey)
	}
	integer := func(m map[string]any, key, legacyKey string) int {
		if n, ok := jsonx.LookupInt(m, key); ok {
			return int(n)
		}
		return int(jsonx.Int(legacy, legacyKey))
	}

	u := &User{
		client:           c,
		Raw:              data,
		ID:               jsonx.Str(data, "rest_id"),
		CreatedAt:        str("core", "created_at", "created_at"),
		Name:             str("core", "name", "name"),
		ScreenName:       str("core", "screen_name", "screen_name"),
		ProfileImageURL:  str("avatar", "image_url", "profile_image_url_https"),
		ProfileBannerURL: str("banner", "image_url", "profile_banner_url"),
		URL:              str("website", "url", "url"),
		// A v1.1 payload keeps `location` as a plain string under the same
		// name; getStr through a non-object reads "" and falls back.
		Location:    str("location", "location", "location"),
		Description: str("profile_bio", "description", "description"),

		IsBlueVerified:       jsonx.Bool(data, "is_blue_verified"),
		Verified:             boolean(jsonx.Map(data, "verification"), "verified", "verified"),
		VerifiedType:         jsonx.FirstNonEmpty(jsonx.Str(data, "verification", "verified_type"), jsonx.Str(legacy, "verified_type")),
		AutomatedLabel:       jsonx.Str(label, "description"),
		NotificationsEnabled: jsonx.Bool(data, "notifications_settings", "notifications_enabled"),
		PossiblySensitive:    boolean(data, "possibly_sensitive", "possibly_sensitive"),
		CanDM:                boolean(jsonx.Map(data, "dm_permissions"), "can_dm", "can_dm"),
		CanMediaTag:          boolean(jsonx.Map(data, "media_permissions"), "can_media_tag", "can_media_tag"),
		WantRetweets:         jsonx.Bool(legacy, "want_retweets"),
		DefaultProfile:       jsonx.Bool(legacy, "default_profile"),
		DefaultProfileImage:  jsonx.Bool(legacy, "default_profile_image"),
		HasCustomTimelines:   jsonx.Bool(legacy, "has_custom_timelines"),

		FollowersCount:       integer(relCounts, "followers", "followers_count"),
		FastFollowersCount:   int(jsonx.Int(legacy, "fast_followers_count")),
		NormalFollowersCount: int(jsonx.Int(legacy, "normal_followers_count")),
		FollowingCount:       integer(relCounts, "following", "friends_count"),
		FavouritesCount:      integer(jsonx.Map(data, "action_counts"), "favorites_count", "favourites_count"),
		ListedCount:          int(jsonx.Int(legacy, "listed_count")),
		MediaCount:           integer(tweetCounts, "media_tweets", "media_count"),
		StatusesCount:        integer(tweetCounts, "tweets", "statuses_count"),

		IsTranslator:            jsonx.Bool(legacy, "is_translator"),
		TranslatorType:          jsonx.FirstNonEmpty(jsonx.Str(data, "profile_translation", "translator_type"), jsonx.Str(legacy, "translator_type")),
		ProfileInterstitialType: jsonx.FirstNonEmpty(jsonx.Str(data, "profile_metadata", "profile_interstitial_type"), jsonx.Str(legacy, "profile_interstitial_type")),
		WithheldInCountries:     jsonx.Strs(legacy, "withheld_in_countries"),
		Protected:               boolean(jsonx.Map(data, "privacy"), "protected", "protected"),

		Following:     boolean(rel, "following", "following"),
		FollowedBy:    boolean(rel, "followed_by", "followed_by"),
		Blocking:      boolean(rel, "blocking", "blocking"),
		BlockedBy:     boolean(rel, "blocked_by", "blocked_by"),
		Muting:        boolean(rel, "muting", "muting"),
		LiveFollowing: boolean(rel, "live_following", "live_following"),
	}

	u.DescriptionURLs = jsonx.Slice(data, "profile_bio", "entities", "description", "urls")
	if len(u.DescriptionURLs) == 0 {
		u.DescriptionURLs = jsonx.Slice(legacy, "entities", "description", "urls")
	}
	u.URLs = jsonx.Slice(data, "profile_bio", "entities", "url", "urls")
	if len(u.URLs) == 0 {
		u.URLs = jsonx.Slice(legacy, "entities", "url", "urls")
	}
	u.PinnedTweetIDs = jsonx.Strs(data, "pinned_items", "tweet_ids_str")
	if len(u.PinnedTweetIDs) == 0 {
		u.PinnedTweetIDs = jsonx.Strs(legacy, "pinned_tweet_ids_str")
	}
	// X sends the string "None" rather than null for an unlabelled account.
	if l := jsonx.Str(data, "parody_commentary_fan_label"); l != "None" {
		u.ParodyCommentaryFanLabel = l
	}
	u.IsAutomated = u.AutomatedLabel == "Automated"
	if m := automatedByRe.FindStringSubmatch(jsonx.Str(label, "longDescription", "text")); m != nil {
		u.AutomatedBy = m[1]
	}
	return u
}

// CreatedAtTime parses CreatedAt; the zero time when it is missing.
func (u *User) CreatedAtTime() time.Time { return jsonx.ParseTime(u.CreatedAt) }

func (u *User) String() string { return `<User id="` + u.ID + `">` }

// buildUserData reshapes a v1.1 user object into the GraphQL result shape
// Parse reads.
func buildUserData(raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw)+3)
	for k, v := range raw {
		out[k] = v
	}
	// v1.1 sends both; `id` is a number that loses precision the moment it
	// is re-serialised, `id_str` is the safe one.
	out["rest_id"] = jsonx.FirstNonEmpty(jsonx.Str(raw, "id_str"), jsonx.Str(raw, "id"))
	out["is_blue_verified"] = raw["ext_is_blue_verified"]
	legacy := map[string]any{}
	for _, k := range []string{
		"created_at", "name", "screen_name", "profile_image_url_https", "location",
		"description", "entities", "pinned_tweet_ids_str", "verified", "possibly_sensitive",
		"can_dm", "can_media_tag", "want_retweets", "default_profile", "default_profile_image",
		"has_custom_timelines", "followers_count", "fast_followers_count", "normal_followers_count",
		"friends_count", "favourites_count", "listed_count", "media_count", "statuses_count",
		"is_translator", "translator_type", "withheld_in_countries", "url", "profile_banner_url",
	} {
		legacy[k] = raw[k]
	}
	out["legacy"] = legacy
	return out
}

// ParseV11 builds a User from a v1.1 user object as X sends it.
func ParseV11(c *twitg0.Client, raw map[string]any) *User {
	return Parse(c, buildUserData(raw))
}
