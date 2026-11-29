package communities

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// CommunityTweetType selects the tab of a community's tweets.
type CommunityTweetType string

const (
	CommunityTweetsTop    CommunityTweetType = "Top"
	CommunityTweetsLatest CommunityTweetType = "Latest"
	CommunityTweetsMedia  CommunityTweetType = "Media"
)

// CommunityCreator is the account that created a community.
type CommunityCreator struct {
	ID         string
	ScreenName string
	Verified   bool
	// User is the full account, when X ships more than the summary above.
	User *users.User
}

// CommunityRule is one rule of a community.
type CommunityRule struct {
	ID   string
	Name string
}

// CommunityMember is an account as listed among the members or moderators
// of a community.
type CommunityMember struct {
	ID                  string
	Name                string
	ScreenName          string
	ProfileImageURL     string
	CommunityRole       string // e.g. "Admin", "Moderator", "Member"
	IsBlueVerified      bool
	Verified            bool
	Protected           bool
	Following           bool
	FollowedBy          bool
	Blocking            bool
	FollowRequestSent   bool
	SuperFollowing      bool
	SuperFollowEligible bool
	SuperFollowedBy     bool
	SmartBlocking       bool

	// Raw is the payload the member was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

// newCommunityMember builds a CommunityMember, or returns nil for an entry X
// could not resolve (it arrives without rest_id).
func newCommunityMember(c *twitg0.Client, data map[string]any) *CommunityMember {
	id := jsonx.Str(data, "rest_id")
	if id == "" {
		return nil
	}
	// The current documents drop `legacy` and split the same fields across
	// typed objects, so both shapes have to be read. The typed object wins
	// whenever it has the key, even when false.
	legacy := jsonx.Map(data, "legacy")
	flag := func(m map[string]any, key string) bool {
		if jsonx.Has(m, key) {
			return jsonx.Bool(m, key)
		}
		return jsonx.Bool(legacy, key)
	}
	rel := jsonx.Map(data, "relationship_perspectives")
	return &CommunityMember{
		client:              c,
		Raw:                 data,
		ID:                  id,
		Name:                jsonx.FirstNonEmpty(jsonx.Str(data, "core", "name"), jsonx.Str(legacy, "name")),
		ScreenName:          jsonx.FirstNonEmpty(jsonx.Str(data, "core", "screen_name"), jsonx.Str(legacy, "screen_name")),
		ProfileImageURL:     jsonx.FirstNonEmpty(jsonx.Str(data, "avatar", "image_url"), jsonx.Str(legacy, "profile_image_url_https")),
		CommunityRole:       jsonx.Str(data, "community_role"),
		IsBlueVerified:      jsonx.Bool(data, "is_blue_verified"),
		Verified:            flag(jsonx.Map(data, "verification"), "verified"),
		Protected:           flag(jsonx.Map(data, "privacy"), "protected"),
		Following:           flag(rel, "following"),
		FollowedBy:          flag(rel, "followed_by"),
		Blocking:            flag(rel, "blocking"),
		FollowRequestSent:   flag(data, "follow_request_sent"),
		SuperFollowing:      jsonx.Bool(data, "super_following"),
		SuperFollowEligible: jsonx.Bool(data, "super_follow_eligible"),
		SuperFollowedBy:     jsonx.Bool(data, "super_followed_by"),
		SmartBlocking:       jsonx.Bool(data, "smart_blocking"),
	}
}

func (m *CommunityMember) String() string { return `<CommunityMember id="` + m.ID + `">` }

// Community is an X community.
type Community struct {
	ID          string
	Name        string
	Description string
	MemberCount int
	IsNSFW      bool
	// MembersFacepile holds the profile image URLs of a few members, one
	// entry per member X lists: "" stands for a member without a picture
	// (None in twifork), so positions line up with the payload.
	MembersFacepile []string
	Banner          map[string]any // media info of the banner
	IsMember        bool           // the viewer is a member
	Role            string         // the viewer's role in the community
	Creator         *CommunityCreator
	Admin           *users.User
	JoinPolicy      string
	InvitesPolicy   string
	CreatedAt       int64 // creation time as X sent it, epoch milliseconds
	IsPinned        bool
	Rules           []CommunityRule

	// Raw is the payload the community was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

// newCommunity builds a Community, or returns nil when X did not resolve it:
// an unknown id is answered with an empty result. The id is read from
// rest_id only; see communityAdoptIDStr for the payloads that lack it.
func newCommunity(c *twitg0.Client, data map[string]any) *Community {
	id := jsonx.Str(data, "rest_id")
	if id == "" {
		return nil
	}
	cm := &Community{
		client:        c,
		Raw:           data,
		ID:            id,
		Name:          jsonx.Str(data, "name"),
		Description:   jsonx.Str(data, "description"),
		MemberCount:   int(jsonx.Int(data, "member_count")),
		IsNSFW:        jsonx.Bool(data, "is_nsfw"),
		Banner:        jsonx.Map(data, "default_banner_media", "media_info"),
		IsMember:      jsonx.Bool(data, "is_member"),
		Role:          jsonx.Str(data, "role"),
		JoinPolicy:    jsonx.Str(data, "join_policy"),
		InvitesPolicy: jsonx.Str(data, "invites_policy"),
		CreatedAt:     jsonx.Int(data, "created_at"),
		IsPinned:      jsonx.Bool(data, "is_pinned"),
	}
	faces := jsonx.Slice(data, "members_facepile_results")
	for i := range faces {
		cm.MembersFacepile = append(cm.MembersFacepile, jsonx.FirstNonEmpty(
			jsonx.Str(faces, i, "result", "avatar", "image_url"),
			jsonx.Str(faces, i, "result", "legacy", "profile_image_url_https")))
	}
	if creator := jsonx.Map(data, "creator_results", "result"); creator != nil {
		cm.Creator = newCommunityCreator(c, creator)
	}
	if admin := jsonx.Map(data, "admin_results", "result"); admin != nil {
		cm.Admin = users.Parse(c, admin)
	}
	rules := jsonx.Slice(data, "rules")
	for i := range rules {
		cm.Rules = append(cm.Rules, CommunityRule{ID: jsonx.Str(rules, i, "rest_id"), Name: jsonx.Str(rules, i, "name")})
	}
	return cm
}

func newCommunityCreator(c *twitg0.Client, data map[string]any) *CommunityCreator {
	if jsonx.Has(data, "rest_id") {
		u := users.Parse(c, data)
		return &CommunityCreator{ID: u.ID, ScreenName: u.ScreenName, Verified: u.Verified, User: u}
	}
	// The summary shape has no rest_id, only the base64 global id
	// "User:<id>".
	cr := &CommunityCreator{
		ScreenName: jsonx.FirstNonEmpty(jsonx.Str(data, "core", "screen_name"), jsonx.Str(data, "legacy", "screen_name")),
		Verified:   jsonx.Bool(data, "legacy", "verified"),
	}
	if jsonx.Has(data, "verification", "verified") {
		cr.Verified = jsonx.Bool(data, "verification", "verified")
	}
	if raw, err := base64.StdEncoding.DecodeString(jsonx.Str(data, "id")); err == nil {
		cr.ID = strings.TrimPrefix(string(raw), "User:")
	}
	return cr
}

func (cm *Community) String() string { return `<Community id="` + cm.ID + `">` }

// GetTweets retrieves tweets of the community; a count of 0 asks for 40.
func (cm *Community) GetTweets(ctx context.Context, tweetType CommunityTweetType, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return GetTweets(ctx, cm.client, cm.ID, tweetType, count, cursor)
}

// Join joins the community.
func (cm *Community) Join(ctx context.Context) (*Community, error) {
	return Join(ctx, cm.client, cm.ID)
}

// Leave leaves the community.
func (cm *Community) Leave(ctx context.Context) (*Community, error) {
	return Leave(ctx, cm.client, cm.ID)
}

// RequestToJoin asks to join the community; answer replies to its join
// question and may be empty.
func (cm *Community) RequestToJoin(ctx context.Context, answer string) (*Community, error) {
	return RequestToJoin(ctx, cm.client, cm.ID, answer)
}

// GetMembers retrieves the members of the community; a count of 0 asks for
// 20.
func (cm *Community) GetMembers(ctx context.Context, count int, cursor string) (*twitg0.Result[*CommunityMember], error) {
	return GetMembers(ctx, cm.client, cm.ID, count, cursor)
}

// GetModerators retrieves the moderators of the community; a count of 0 asks
// for 20.
func (cm *Community) GetModerators(ctx context.Context, count int, cursor string) (*twitg0.Result[*CommunityMember], error) {
	return GetModerators(ctx, cm.client, cm.ID, count, cursor)
}

// SearchTweet searches tweets in the community; a count of 0 asks for 20.
func (cm *Community) SearchTweet(ctx context.Context, query string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	return SearchTweets(ctx, cm.client, cm.ID, query, count, cursor)
}

// Update refreshes the community in place.
func (cm *Community) Update(ctx context.Context) error {
	fresh, err := Get(ctx, cm.client, cm.ID)
	if err != nil {
		return err
	}
	*cm = *fresh
	return nil
}

// FromTweet is the community t was posted in (twifork's tweet.community).
// GetTimeline is the call that fills it in; on tweets from any other call it
// is nil. c is the client later calls on the community go through.
func FromTweet(c *twitg0.Client, t *tweets.Tweet) *Community {
	if t == nil {
		return nil
	}
	// The embedded community has no rest_id of its own: GetTimeline writes
	// it (communityAdoptIDStr), which is what tells its tweets apart here.
	return newCommunity(c, jsonx.Map(t.Raw, "community_results", "result"))
}

// communityAdoptIDStr copies id_str to rest_id, in place, and returns data.
// Mutations and tweets embed the community with id_str only, while
// newCommunity reads rest_id like the community documents have it.
func communityAdoptIDStr(data map[string]any) map[string]any {
	if id, ok := data["id_str"]; ok {
		data["rest_id"] = id
	}
	return data
}

// communityOrNotFound builds the community at data, or reports ErrNotFound
// for a community X did not resolve.
func communityOrNotFound(c *twitg0.Client, data map[string]any) (*Community, error) {
	if cm := newCommunity(c, data); cm != nil {
		return cm, nil
	}
	return nil, core.NewErr(twitg0.ErrNotFound, "the community does not exist")
}

// communitySliceCursor is the cursor to the next page of a community slice
// (search results, members, moderators); "" on the last page.
func communitySliceCursor(resp any) string {
	// slice_info is where the slice keeps it; the generic search is only for
	// a response laid out differently.
	if cursor := jsonx.Str(jsonx.FindFirstMap(resp, "slice_info"), "next_cursor"); cursor != "" {
		return cursor
	}
	cursor, _ := jsonx.FindFirst(resp, "next_cursor").(string)
	return cursor
}

// communityEntryTweets builds the tweets of the timeline entries whose id
// starts with one of prefixes.
func communityEntryTweets(c *twitg0.Client, entries []any, prefixes ...string) []*tweets.Tweet {
	var tweetsList []*tweets.Tweet
	for _, entry := range entries {
		id := jsonx.Str(entry, "entryId")
		for _, p := range prefixes {
			if strings.HasPrefix(id, p) {
				if t := tweets.FromData(c, entry); t != nil {
					tweetsList = append(tweetsList, t)
				}
				break
			}
		}
	}
	return tweetsList
}

// Search searches communities.
func Search(ctx context.Context, c *twitg0.Client, query, cursor string) (*twitg0.Result[*Community], error) {
	v := core.Vars{"query": query}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLSearchCommunity, v, nil, nil)
	if err != nil {
		return nil, err
	}
	var communities []*Community
	for _, item := range jsonx.FindFirstSlice(resp, "items_results") {
		if cm := newCommunity(c, jsonx.Map(item, "result")); cm != nil {
			communities = append(communities, cm)
		}
	}
	return core.NewResult(communities, 0, communitySliceCursor(resp), "", func(ctx context.Context, cur string) (*twitg0.Result[*Community], error) {
		return Search(ctx, c, query, cur)
	}), nil
}

// Get fetches a community by id. It returns ErrNotFound for an unknown id.
func Get(ctx context.Context, c *twitg0.Client, communityID string) (*Community, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLCommunityQuery, core.Vars{"communityId": communityID}, core.Vars{
		"c9s_list_members_action_api_enabled": false,
		"c9s_superc9s_indication_enabled":     false,
	}, nil)
	if err != nil {
		return nil, err
	}
	// The community is read by path first: it embeds its creator, its admin
	// and a few members, each under a `result` of its own.
	data := jsonx.Map(resp, "data", "communityResults", "result")
	if data == nil {
		data = jsonx.FindFirstMap(resp, "result")
	}
	return communityOrNotFound(c, data)
}

// GetTweets retrieves the tweets of one tab of a community; a count of 0
// asks for 40.
func GetTweets(ctx context.Context, c *twitg0.Client, communityID string, tweetType CommunityTweetType, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	count = core.CountOr(count, 40)
	v := core.Vars{"communityId": communityID, "count": count, "withCommunity": true}
	endpoint := api.GQLCommunityTweetsTimeline
	switch tweetType {
	case CommunityTweetsMedia:
		endpoint = api.GQLCommunityMediaTimeline
	case CommunityTweetsTop:
		v["rankingMode"] = "Relevance"
	case CommunityTweetsLatest:
		v["rankingMode"] = "Recency"
	default:
		return nil, fmt.Errorf("twitg0: invalid community tweet type %q", tweetType)
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, api.CommunityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	items := entries
	if tweetType == CommunityTweetsMedia {
		// The media grid is one module: the first page ships it whole,
		// later pages only add items to it.
		if cursor == "" {
			items = jsonx.Slice(entries, 0, "content", "items")
		} else {
			items = jsonx.FindFirstSlice(resp, "moduleItems")
		}
	}
	tweetsList := communityEntryTweets(c, items, "tweet", "communities-grid")
	return core.NewResult(tweetsList, count, jsonx.LastCursor(entries), jsonx.CursorAt(entries, -2), func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return GetTweets(ctx, c, communityID, tweetType, count, cur)
	}), nil
}

// GetTimeline retrieves the tweets of the communities the authenticated
// account has joined; a count of 0 asks for 20. FromTweet finds the community
// of each.
func GetTimeline(ctx context.Context, c *twitg0.Client, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{"count": count, "withCommunity": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLCommunitiesMainPageTimeline, v, api.CommunityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	var tweetsList []*tweets.Tweet
	for _, t := range communityEntryTweets(c, entries, "tweet") {
		// A promoted entry belongs to no community.
		data := jsonx.Map(t.Raw, "community_results", "result")
		if data == nil {
			continue
		}
		if _, err := communityOrNotFound(c, communityAdoptIDStr(data)); err != nil {
			return nil, err
		}
		tweetsList = append(tweetsList, t)
	}
	return core.NewResult(tweetsList, count, jsonx.LastCursor(entries), jsonx.CursorAt(entries, -2), func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return GetTimeline(ctx, c, count, cur)
	}), nil
}

// Join joins a community and returns it.
func Join(ctx context.Context, c *twitg0.Client, communityID string) (*Community, error) {
	return communityMembership(ctx, c, api.GQLJoinCommunity, "community_join", communityID)
}

// Leave leaves a community and returns it.
func Leave(ctx context.Context, c *twitg0.Client, communityID string) (*Community, error) {
	return communityMembership(ctx, c, api.GQLLeaveCommunity, "community_leave", communityID)
}

func communityMembership(ctx context.Context, c *twitg0.Client, endpoint, key, communityID string) (*Community, error) {
	resp, _, err := core.From(c).GQLPost(ctx, endpoint, core.Vars{"communityId": communityID}, api.JoinCommunityFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp, "data", key)
	if data == nil {
		return nil, core.MissingError(resp, twitg0.ErrNotFound, "the community does not exist")
	}
	return communityOrNotFound(c, communityAdoptIDStr(data))
}

// RequestToJoin asks to join a community that reviews its members.
// answer replies to the community's join question and may be empty. It
// returns ErrNotFound when X answers without the community.
func RequestToJoin(ctx context.Context, c *twitg0.Client, communityID, answer string) (*Community, error) {
	resp, _, err := core.From(c).GQLPost(ctx, api.GQLRequestToJoinCommunity,
		core.Vars{"communityId": communityID, "answer": answer}, api.JoinCommunityFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := jsonx.FindFirstMap(resp, "result")
	if data == nil {
		return nil, core.NewErr(twitg0.ErrNotFound, "the community does not exist")
	}
	return communityOrNotFound(c, communityAdoptIDStr(data))
}

// communityUsers retrieves one page of a community's member slice; a count of
// 0 asks for 20.
func communityUsers(ctx context.Context, c *twitg0.Client, endpoint, communityID string, count int, cursor string) (*twitg0.Result[*CommunityMember], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{"communityId": communityID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, core.Vars{"responsive_web_graphql_timeline_navigation_enabled": true}, nil)
	if err != nil {
		return nil, err
	}
	var members []*CommunityMember
	for _, item := range jsonx.FindFirstSlice(resp, "items_results") {
		data := jsonx.Map(item, "result")
		if jsonx.Str(data, "__typename") != "User" {
			continue
		}
		if m := newCommunityMember(c, data); m != nil {
			members = append(members, m)
		}
	}
	return core.NewResult(members, count, communitySliceCursor(resp), "", func(ctx context.Context, cur string) (*twitg0.Result[*CommunityMember], error) {
		return communityUsers(ctx, c, endpoint, communityID, count, cur)
	}), nil
}

// GetMembers retrieves the members of a community; a count of 0 asks for 20.
func GetMembers(ctx context.Context, c *twitg0.Client, communityID string, count int, cursor string) (*twitg0.Result[*CommunityMember], error) {
	return communityUsers(ctx, c, api.GQLMembersSliceTimelineQuery, communityID, count, cursor)
}

// GetModerators retrieves the moderators of a community; a count of 0 asks
// for 20.
func GetModerators(ctx context.Context, c *twitg0.Client, communityID string, count int, cursor string) (*twitg0.Result[*CommunityMember], error) {
	return communityUsers(ctx, c, api.GQLModeratorsSliceTimelineQuery, communityID, count, cursor)
}

// SearchTweets searches tweets in a community; a count of 0 asks for 20.
func SearchTweets(ctx context.Context, c *twitg0.Client, communityID, query string, count int, cursor string) (*twitg0.Result[*tweets.Tweet], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{
		"count":                    count,
		"query":                    query,
		"communityId":              communityID,
		"includePromotedContent":   false,
		"withBirdwatchNotes":       true,
		"withVoice":                false,
		"isListMemberTargetUserId": "0",
		"withCommunity":            false,
		"withSafetyModeUserFields": true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLCommunityTweetSearchModuleQuery, v, api.CommunityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := jsonx.FindFirstSlice(resp, "entries")
	tweetsList := communityEntryTweets(c, entries, "tweet")
	return core.NewResult(tweetsList, count, jsonx.LastCursor(entries), jsonx.CursorAt(entries, -2), func(ctx context.Context, cur string) (*twitg0.Result[*tweets.Tweet], error) {
		return SearchTweets(ctx, c, communityID, query, count, cur)
	}), nil
}
