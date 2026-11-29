package twitg0

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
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
	User *User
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

	client *Client
}

// newCommunityMember builds a CommunityMember, or returns nil for an entry X
// could not resolve (it arrives without rest_id).
func newCommunityMember(c *Client, data map[string]any) *CommunityMember {
	id := getStr(data, "rest_id")
	if id == "" {
		return nil
	}
	// The current documents drop `legacy` and split the same fields across
	// typed objects, so both shapes have to be read. The typed object wins
	// whenever it has the key, even when false.
	legacy := getMap(data, "legacy")
	flag := func(m map[string]any, key string) bool {
		if has(m, key) {
			return getBool(m, key)
		}
		return getBool(legacy, key)
	}
	rel := getMap(data, "relationship_perspectives")
	return &CommunityMember{
		client:              c,
		Raw:                 data,
		ID:                  id,
		Name:                firstNonEmpty(getStr(data, "core", "name"), getStr(legacy, "name")),
		ScreenName:          firstNonEmpty(getStr(data, "core", "screen_name"), getStr(legacy, "screen_name")),
		ProfileImageURL:     firstNonEmpty(getStr(data, "avatar", "image_url"), getStr(legacy, "profile_image_url_https")),
		CommunityRole:       getStr(data, "community_role"),
		IsBlueVerified:      getBool(data, "is_blue_verified"),
		Verified:            flag(getMap(data, "verification"), "verified"),
		Protected:           flag(getMap(data, "privacy"), "protected"),
		Following:           flag(rel, "following"),
		FollowedBy:          flag(rel, "followed_by"),
		Blocking:            flag(rel, "blocking"),
		FollowRequestSent:   flag(data, "follow_request_sent"),
		SuperFollowing:      getBool(data, "super_following"),
		SuperFollowEligible: getBool(data, "super_follow_eligible"),
		SuperFollowedBy:     getBool(data, "super_followed_by"),
		SmartBlocking:       getBool(data, "smart_blocking"),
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
	// entry per member X lists: "" stands for a member without a picture,
	// so positions line up with the payload.
	MembersFacepile []string
	Banner          map[string]any // media info of the banner
	IsMember        bool           // the viewer is a member
	Role            string         // the viewer's role in the community
	// Creator is nil when X does not name one. X ships either the full
	// account or a three-field summary; ID, ScreenName and Verified are set
	// in both cases and Creator.User only in the first.
	Creator       *CommunityCreator
	Admin         *User
	JoinPolicy    string
	InvitesPolicy string
	CreatedAt     int64 // creation time as X sent it, epoch milliseconds
	IsPinned      bool
	Rules         []CommunityRule

	// Raw is the payload the community was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

// newCommunity builds a Community, or returns nil when X did not resolve it:
// an unknown id is answered with an empty result. The id is read from
// rest_id only; see communityAdoptIDStr for the payloads that lack it.
func newCommunity(c *Client, data map[string]any) *Community {
	id := getStr(data, "rest_id")
	if id == "" {
		return nil
	}
	cm := &Community{
		client:        c,
		Raw:           data,
		ID:            id,
		Name:          getStr(data, "name"),
		Description:   getStr(data, "description"),
		MemberCount:   int(getInt(data, "member_count")),
		IsNSFW:        getBool(data, "is_nsfw"),
		Banner:        getMap(data, "default_banner_media", "media_info"),
		IsMember:      getBool(data, "is_member"),
		Role:          getStr(data, "role"),
		JoinPolicy:    getStr(data, "join_policy"),
		InvitesPolicy: getStr(data, "invites_policy"),
		CreatedAt:     getInt(data, "created_at"),
		IsPinned:      getBool(data, "is_pinned"),
	}
	faces := getSlice(data, "members_facepile_results")
	for i := range faces {
		cm.MembersFacepile = append(cm.MembersFacepile, firstNonEmpty(
			getStr(faces, i, "result", "avatar", "image_url"),
			getStr(faces, i, "result", "legacy", "profile_image_url_https")))
	}
	if creator := getMap(data, "creator_results", "result"); creator != nil {
		cm.Creator = newCommunityCreator(c, creator)
	}
	if admin := getMap(data, "admin_results", "result"); admin != nil {
		cm.Admin = newUser(c, admin)
	}
	rules := getSlice(data, "rules")
	for i := range rules {
		cm.Rules = append(cm.Rules, CommunityRule{ID: getStr(rules, i, "rest_id"), Name: getStr(rules, i, "name")})
	}
	return cm
}

func newCommunityCreator(c *Client, data map[string]any) *CommunityCreator {
	if has(data, "rest_id") {
		u := newUser(c, data)
		return &CommunityCreator{ID: u.ID, ScreenName: u.ScreenName, Verified: u.Verified, User: u}
	}
	// The summary shape has no rest_id, only the base64 global id
	// "User:<id>".
	cr := &CommunityCreator{
		ScreenName: firstNonEmpty(getStr(data, "core", "screen_name"), getStr(data, "legacy", "screen_name")),
		Verified:   getBool(data, "legacy", "verified"),
	}
	if has(data, "verification", "verified") {
		cr.Verified = getBool(data, "verification", "verified")
	}
	if raw, err := base64.StdEncoding.DecodeString(getStr(data, "id")); err == nil {
		cr.ID = strings.TrimPrefix(string(raw), "User:")
	}
	return cr
}

func (cm *Community) String() string { return `<Community id="` + cm.ID + `">` }

// GetTweets retrieves tweets of the community; a count of 0 asks for 40.
func (cm *Community) GetTweets(ctx context.Context, tweetType CommunityTweetType, count int, cursor string) (*Result[*Tweet], error) {
	return cm.client.GetCommunityTweets(ctx, cm.ID, tweetType, count, cursor)
}

// Join joins the community.
func (cm *Community) Join(ctx context.Context) (*Community, error) {
	return cm.client.JoinCommunity(ctx, cm.ID)
}

// Leave leaves the community.
func (cm *Community) Leave(ctx context.Context) (*Community, error) {
	return cm.client.LeaveCommunity(ctx, cm.ID)
}

// RequestToJoin asks to join the community; answer replies to its join
// question and may be empty.
func (cm *Community) RequestToJoin(ctx context.Context, answer string) (*Community, error) {
	return cm.client.RequestToJoinCommunity(ctx, cm.ID, answer)
}

// GetMembers retrieves the members of the community; a count of 0 asks for
// 20.
func (cm *Community) GetMembers(ctx context.Context, count int, cursor string) (*Result[*CommunityMember], error) {
	return cm.client.GetCommunityMembers(ctx, cm.ID, count, cursor)
}

// GetModerators retrieves the moderators of the community; a count of 0 asks
// for 20.
func (cm *Community) GetModerators(ctx context.Context, count int, cursor string) (*Result[*CommunityMember], error) {
	return cm.client.GetCommunityModerators(ctx, cm.ID, count, cursor)
}

// SearchTweet searches tweets in the community; a count of 0 asks for 20.
func (cm *Community) SearchTweet(ctx context.Context, query string, count int, cursor string) (*Result[*Tweet], error) {
	return cm.client.SearchCommunityTweet(ctx, cm.ID, query, count, cursor)
}

// Update refreshes the community in place.
func (cm *Community) Update(ctx context.Context) error {
	fresh, err := cm.client.GetCommunity(ctx, cm.ID)
	if err != nil {
		return err
	}
	*cm = *fresh
	return nil
}

// Community is the community the tweet was posted in. GetCommunitiesTimeline
// is the call that fills it in; on tweets from any other call it is nil.
func (t *Tweet) Community() *Community {
	if t == nil {
		return nil
	}
	// The embedded community has no rest_id of its own:
	// GetCommunitiesTimeline writes it (communityAdoptIDStr), which is what
	// tells its tweets apart here.
	return newCommunity(t.client, getMap(t.Raw, "community_results", "result"))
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
func (c *Client) communityOrNotFound(data map[string]any) (*Community, error) {
	if cm := newCommunity(c, data); cm != nil {
		return cm, nil
	}
	return nil, newErr(ErrNotFound, "the community does not exist")
}

// communitySliceCursor is the cursor to the next page of a community slice
// (search results, members, moderators); "" on the last page.
func communitySliceCursor(resp any) string {
	// slice_info is where the slice keeps it; the generic search is only
	// for a response laid out differently.
	if cursor := getStr(findFirstMap(resp, "slice_info"), "next_cursor"); cursor != "" {
		return cursor
	}
	cursor, _ := findFirst(resp, "next_cursor").(string)
	return cursor
}

// communityEntryTweets builds the tweets of the timeline entries whose id
// starts with one of prefixes.
func communityEntryTweets(c *Client, entries []any, prefixes ...string) []*Tweet {
	var tweets []*Tweet
	for _, entry := range entries {
		id := getStr(entry, "entryId")
		for _, p := range prefixes {
			if strings.HasPrefix(id, p) {
				if t := tweetFromData(c, entry); t != nil {
					tweets = append(tweets, t)
				}
				break
			}
		}
	}
	return tweets
}

// SearchCommunity searches communities.
func (c *Client) SearchCommunity(ctx context.Context, query, cursor string) (*Result[*Community], error) {
	v := vars{"query": query}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlSearchCommunity, v, nil, nil)
	if err != nil {
		return nil, err
	}
	var communities []*Community
	for _, item := range findFirstSlice(resp, "items_results") {
		if cm := newCommunity(c, getMap(item, "result")); cm != nil {
			communities = append(communities, cm)
		}
	}
	return newResult(communities, 0, communitySliceCursor(resp), "", func(ctx context.Context, cur string) (*Result[*Community], error) {
		return c.SearchCommunity(ctx, query, cur)
	}), nil
}

// GetCommunity fetches a community by id. It returns ErrNotFound for an
// unknown id.
func (c *Client) GetCommunity(ctx context.Context, communityID string) (*Community, error) {
	resp, _, err := c.gqlGet(ctx, gqlCommunityQuery, vars{"communityId": communityID}, vars{
		"c9s_list_members_action_api_enabled": false,
		"c9s_superc9s_indication_enabled":     false,
	}, nil)
	if err != nil {
		return nil, err
	}
	// The community is read by path first: it embeds its creator, its admin
	// and a few members, each under a `result` of its own, and a search
	// that visits keys in sorted order must not be left to pick among them.
	data := getMap(resp, "data", "communityResults", "result")
	if data == nil {
		data = findFirstMap(resp, "result")
	}
	return c.communityOrNotFound(data)
}

// GetCommunityTweets retrieves the tweets of one tab of a community; a count
// of 0 asks for 40.
func (c *Client) GetCommunityTweets(ctx context.Context, communityID string, tweetType CommunityTweetType, count int, cursor string) (*Result[*Tweet], error) {
	count = blcCount(count, 40)
	v := vars{"communityId": communityID, "count": count, "withCommunity": true}
	endpoint := gqlCommunityTweetsTimeline
	switch tweetType {
	case CommunityTweetsMedia:
		endpoint = gqlCommunityMediaTimeline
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
	resp, _, err := c.gqlGet(ctx, endpoint, v, communityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	items := entries
	if tweetType == CommunityTweetsMedia {
		// The media grid is one module: the first page ships it whole,
		// later pages only add items to it.
		if cursor == "" {
			items = getSlice(entries, 0, "content", "items")
		} else {
			items = findFirstSlice(resp, "moduleItems")
		}
	}
	tweets := communityEntryTweets(c, items, "tweet", "communities-grid")
	return newResult(tweets, count, lastCursor(entries), cursorAt(entries, -2), func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetCommunityTweets(ctx, communityID, tweetType, count, cur)
	}), nil
}

// GetCommunitiesTimeline retrieves the tweets of the communities the
// authenticated account has joined; a count of 0 asks for 20. Every tweet
// has its Community.
func (c *Client) GetCommunitiesTimeline(ctx context.Context, count int, cursor string) (*Result[*Tweet], error) {
	count = blcCount(count, 20)
	v := vars{"count": count, "withCommunity": true}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlCommunitiesMainPageTimeline, v, communityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	var tweets []*Tweet
	for _, t := range communityEntryTweets(c, entries, "tweet") {
		// A promoted entry belongs to no community.
		data := getMap(t.Raw, "community_results", "result")
		if data == nil {
			continue
		}
		if _, err := c.communityOrNotFound(communityAdoptIDStr(data)); err != nil {
			return nil, err
		}
		tweets = append(tweets, t)
	}
	return newResult(tweets, count, lastCursor(entries), cursorAt(entries, -2), func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.GetCommunitiesTimeline(ctx, count, cur)
	}), nil
}

// JoinCommunity joins a community and returns it.
func (c *Client) JoinCommunity(ctx context.Context, communityID string) (*Community, error) {
	return c.communityMembership(ctx, gqlJoinCommunity, "community_join", communityID)
}

// LeaveCommunity leaves a community and returns it.
func (c *Client) LeaveCommunity(ctx context.Context, communityID string) (*Community, error) {
	return c.communityMembership(ctx, gqlLeaveCommunity, "community_leave", communityID)
}

func (c *Client) communityMembership(ctx context.Context, endpoint, key, communityID string) (*Community, error) {
	resp, _, err := c.gqlPost(ctx, endpoint, vars{"communityId": communityID}, joinCommunityFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := getMap(resp, "data", key)
	if data == nil {
		return nil, blcMissing(resp, ErrNotFound, "the community does not exist")
	}
	return c.communityOrNotFound(communityAdoptIDStr(data))
}

// RequestToJoinCommunity asks to join a community that reviews its members.
// answer replies to the community's join question and may be empty. It
// returns ErrNotFound when X answers without the community.
func (c *Client) RequestToJoinCommunity(ctx context.Context, communityID, answer string) (*Community, error) {
	resp, _, err := c.gqlPost(ctx, gqlRequestToJoinCommunity,
		vars{"communityId": communityID, "answer": answer}, joinCommunityFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := findFirstMap(resp, "result")
	if data == nil {
		return nil, newErr(ErrNotFound, "the community does not exist")
	}
	return c.communityOrNotFound(communityAdoptIDStr(data))
}

// communityUsers retrieves one page of a community's member slice; a count
// of 0 asks for 20.
func (c *Client) communityUsers(ctx context.Context, endpoint, communityID string, count int, cursor string) (*Result[*CommunityMember], error) {
	count = blcCount(count, 20)
	v := vars{"communityId": communityID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, vars{"responsive_web_graphql_timeline_navigation_enabled": true}, nil)
	if err != nil {
		return nil, err
	}
	var members []*CommunityMember
	for _, item := range findFirstSlice(resp, "items_results") {
		data := getMap(item, "result")
		if getStr(data, "__typename") != "User" {
			continue
		}
		if m := newCommunityMember(c, data); m != nil {
			members = append(members, m)
		}
	}
	return newResult(members, count, communitySliceCursor(resp), "", func(ctx context.Context, cur string) (*Result[*CommunityMember], error) {
		return c.communityUsers(ctx, endpoint, communityID, count, cur)
	}), nil
}

// GetCommunityMembers retrieves the members of a community; a count of 0
// asks for 20.
func (c *Client) GetCommunityMembers(ctx context.Context, communityID string, count int, cursor string) (*Result[*CommunityMember], error) {
	return c.communityUsers(ctx, gqlMembersSliceTimelineQuery, communityID, count, cursor)
}

// GetCommunityModerators retrieves the moderators of a community; a count of
// 0 asks for 20.
func (c *Client) GetCommunityModerators(ctx context.Context, communityID string, count int, cursor string) (*Result[*CommunityMember], error) {
	return c.communityUsers(ctx, gqlModeratorsSliceTimelineQuery, communityID, count, cursor)
}

// SearchCommunityTweet searches tweets in a community; a count of 0 asks for
// 20.
func (c *Client) SearchCommunityTweet(ctx context.Context, communityID, query string, count int, cursor string) (*Result[*Tweet], error) {
	count = blcCount(count, 20)
	v := vars{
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
	resp, _, err := c.gqlGet(ctx, gqlCommunityTweetSearchModuleQuery, v, communityTweetsFeatures, nil)
	if err != nil {
		return nil, err
	}
	entries := findFirstSlice(resp, "entries")
	tweets := communityEntryTweets(c, entries, "tweet")
	return newResult(tweets, count, lastCursor(entries), cursorAt(entries, -2), func(ctx context.Context, cur string) (*Result[*Tweet], error) {
		return c.SearchCommunityTweet(ctx, communityID, query, count, cur)
	}), nil
}
