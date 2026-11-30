package users

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// relationsMutate posts a v1.1 relationship change (follow, block, mute and
// their opposites) and returns the account it was applied to.
func relationsMutate(ctx context.Context, c *twitg0.Client, endpoint string, form url.Values) (*User, error) {
	// The base headers pin the content type to JSON, which would mislabel
	// the form body.
	resp, _, err := core.From(c).Post(ctx, endpoint, &core.Call{Header: core.From(c).FormHeaders(), Form: form})
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp)
	if data == nil {
		return nil, core.NewErr(twitg0.ErrTwitter, "unexpected response to %s", endpoint[strings.LastIndex(endpoint, "/1.1/")+1:])
	}
	return ParseV11(c, data), nil
}

func relationsFriendshipForm(userID string) url.Values {
	form := url.Values{"user_id": {userID}}
	for _, k := range []string{
		"include_profile_interstitial_type", "include_blocking", "include_blocked_by",
		"include_followed_by", "include_want_retweets", "include_mute_edge", "include_can_dm",
		"include_can_media_tag", "include_ext_is_blue_verified", "include_ext_verified_type",
		"include_ext_profile_image_shape", "skip_status",
	} {
		form.Set(k, "1")
	}
	return form
}

// Follow follows a user and returns the followed account.
func Follow(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11CreateFriendships, relationsFriendshipForm(userID))
}

// Unfollow unfollows a user and returns the unfollowed account.
func Unfollow(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11DestroyFriendships, relationsFriendshipForm(userID))
}

// Block blocks a user and returns the blocked account.
func Block(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11CreateBlocks, url.Values{"user_id": {userID}})
}

// Unblock unblocks a user and returns the unblocked account.
func Unblock(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11DestroyBlocks, url.Values{"user_id": {userID}})
}

// Mute mutes a user and returns the muted account.
func Mute(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11CreateMutes, url.Values{"user_id": {userID}})
}

// Unmute unmutes a user and returns the unmuted account.
func Unmute(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	return relationsMutate(ctx, c, api.V11DestroyMutes, url.Values{"user_id": {userID}})
}

// relationsTimeline reads one page of a GraphQL user timeline: followers,
// following, subscriptions, or - with an empty userID - the logged in
// account's muted / blocked accounts. A count of 0 asks for 20.
func relationsTimeline(ctx context.Context, c *twitg0.Client, endpoint, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	count = core.CountOr(count, 20)
	v := core.Vars{"count": count, "includePromotedContent": false}
	if userID != "" {
		v["userId"] = userID
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := core.From(c).GQLGet(ctx, endpoint, v, api.Features, nil)
	if err != nil {
		return nil, err
	}

	// A protected (or suspended / deactivated) account answers with a bare
	// UserUnavailable and no timeline. An empty page would be
	// indistinguishable from an account that follows nobody.
	if jsonx.Str(resp, "data", "user", "result", "__typename") == "UserUnavailable" {
		return nil, core.NewErr(twitg0.ErrUserUnavailable, "%s", jsonx.FirstNonEmpty(
			jsonx.Str(resp, "data", "user", "result", "message"),
			"the account is protected, suspended or deactivated"))
	}

	var users []*User
	// X omits the bottom cursor on the last page; next then stays empty and
	// the walk ends.
	var next string
	for _, item := range jsonx.FindFirstSlice(resp, "entries") {
		id := jsonx.Str(item, "entryId")
		switch {
		case strings.HasPrefix(id, "user"):
			data := userResult(item)
			// An entry without a result is an account hidden by the viewer's
			// "Quality Filter" setting; turning it off on X is the only way
			// to get those accounts listed.
			if data == nil || jsonx.Str(data, "__typename") == "UserUnavailable" {
				continue
			}
			users = append(users, Parse(c, data))
		case strings.HasPrefix(id, "cursor-bottom"):
			next = jsonx.Str(item, "content", "value")
		}
	}
	// X ignores count here the same way it does on timelines (70 users for a
	// requested 20 is normal); newResult keeps the surplus for Next.
	return core.NewResult(users, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*User], error) {
		return relationsTimeline(ctx, c, endpoint, userID, count, cur)
	}), nil
}

// userResultPaths are the places a user result sits in, relative to a
// timeline entry, a module item or an itemContent.
var userResultPaths = [][]any{
	{"content", "itemContent", "user_results", "result"},
	{"item", "itemContent", "user_results", "result"},
	{"itemContent", "user_results", "result"},
	{"user_results", "result"},
}

// userResult returns the user result a timeline entry carries, or nil.
//
// The known paths come before the generic search: a promoted account also
// carries promotedMetadata.advertiser_results.result, which a search in
// document order reaches before user_results.
func userResult(entry any) map[string]any {
	for _, path := range userResultPaths {
		if r := jsonx.Map(entry, path...); r != nil {
			return r
		}
	}
	return jsonx.FindFirstMap(entry, "result")
}

// GetMuted lists the accounts the logged in user has muted; a count of 0
// asks for 20.
func GetMuted(ctx context.Context, c *twitg0.Client, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLMutedAccounts, "", count, cursor)
}

// GetBlocked lists the accounts the logged in user has blocked; a count of 0
// asks for 20.
func GetBlocked(ctx context.Context, c *twitg0.Client, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLBlockedAccounts, "", count, cursor)
}

// GetFollowers lists the followers of a user; a count of 0 asks for 20. It
// returns ErrUserUnavailable for a protected, suspended or deactivated
// account, like the other user timelines below.
func GetFollowers(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLFollowers, userID, count, cursor)
}

// GetVerifiedFollowers lists the verified followers of a user; a count of 0
// asks for 20.
func GetVerifiedFollowers(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLBlueVerifiedFollowers, userID, count, cursor)
}

// GetFollowersYouKnow lists the followers of a user that the logged in
// account follows too; a count of 0 asks for 20.
func GetFollowersYouKnow(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLFollowersYouKnow, userID, count, cursor)
}

// GetFollowing lists the accounts a user follows; a count of 0 asks for 20.
func GetFollowing(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLFollowing, userID, count, cursor)
}

// GetSubscriptions lists the creators a user is subscribed to; a count of 0
// asks for 20.
func GetSubscriptions(ctx context.Context, c *twitg0.Client, userID string, count int, cursor string) (*twitg0.Result[*User], error) {
	return relationsTimeline(ctx, c, api.GQLUserCreatorSubscriptions, userID, count, cursor)
}

// GetLatestFriends lists the accounts a user follows, newest first. Give
// either userID or screenName; a count of 0 asks for 200, the maximum.
func GetLatestFriends(ctx context.Context, c *twitg0.Client, userID, screenName string, count int, cursor string) (*twitg0.Result[*User], error) {
	// X retired the v1.1 friends/list endpoint (it 404s), so this goes
	// through the GraphQL Following timeline, resolving the screen name to
	// an id when needed.
	if userID == "" {
		if screenName == "" {
			return nil, fmt.Errorf("twitg0: a user id or a screen name is required")
		}
		u, err := GetByScreenName(ctx, c, screenName)
		if err != nil {
			return nil, err
		}
		userID = u.ID
	}
	return relationsTimeline(ctx, c, api.GQLFollowing, userID, core.CountOr(count, 200), cursor)
}

// relationsV11Query builds the query of the cursored v1.1 friendship
// endpoints. userID wins over screenName when both are given.
func relationsV11Query(userID, screenName string, count int, cursor string) url.Values {
	q := url.Values{"count": {strconv.Itoa(count)}}
	if userID != "" {
		q.Set("user_id", userID)
	} else if screenName != "" {
		q.Set("screen_name", screenName)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	return q
}

// relationsV11Cursor reads a v1.1 cursor, which is the number 0 when there
// is no page in that direction. 0 reads as "": it is the one cursor value
// that must not be followed, which is what an empty cursor means everywhere
// else in the package.
func relationsV11Cursor(resp any, key string) string {
	if cur := jsonx.Str(resp, key); cur != "0" {
		return cur
	}
	return ""
}

// GetLatestFollowers lists the followers of a user, newest first. Give
// either userID or screenName (neither reads the logged in account); a
// count of 0 asks for 200, the maximum.
func GetLatestFollowers(ctx context.Context, c *twitg0.Client, userID, screenName string, count int, cursor string) (*twitg0.Result[*User], error) {
	count = core.CountOr(count, 200)
	resp, _, err := core.From(c).Get(ctx, api.V11FollowersList, &core.Call{Query: relationsV11Query(userID, screenName, count, cursor)})
	if err != nil {
		return nil, err
	}
	var users []*User
	for _, u := range jsonx.Slice(resp, "users") {
		if data, ok := u.(map[string]any); ok {
			users = append(users, ParseV11(c, data))
		}
	}
	return core.NewResult(users, count, relationsV11Cursor(resp, "next_cursor"), relationsV11Cursor(resp, "previous_cursor"),
		func(ctx context.Context, cur string) (*twitg0.Result[*User], error) {
			return GetLatestFollowers(ctx, c, userID, screenName, count, cur)
		}), nil
}

// relationsIDs reads one page of a v1.1 id list. The ids are strings like
// every other id of the package, although X sends them as numbers.
func relationsIDs(ctx context.Context, c *twitg0.Client, endpoint, userID, screenName string, count int, cursor string) (*twitg0.Result[string], error) {
	count = core.CountOr(count, 5000)
	resp, _, err := core.From(c).Get(ctx, endpoint, &core.Call{Query: relationsV11Query(userID, screenName, count, cursor)})
	if err != nil {
		return nil, err
	}
	return core.NewResult(jsonx.Strs(resp, "ids"), count, relationsV11Cursor(resp, "next_cursor"), relationsV11Cursor(resp, "previous_cursor"),
		func(ctx context.Context, cur string) (*twitg0.Result[string], error) {
			return relationsIDs(ctx, c, endpoint, userID, screenName, count, cur)
		}), nil
}

// GetFollowerIDs lists the ids of the followers of a user. Give either
// userID or screenName; a count of 0 asks for 5000, the maximum.
func GetFollowerIDs(ctx context.Context, c *twitg0.Client, userID, screenName string, count int, cursor string) (*twitg0.Result[string], error) {
	return relationsIDs(ctx, c, api.V11FollowersIds, userID, screenName, count, cursor)
}

// GetFriendIDs lists the ids of the accounts a user follows. Give either
// userID or screenName; a count of 0 asks for 5000, the maximum.
func GetFriendIDs(ctx context.Context, c *twitg0.Client, userID, screenName string, count int, cursor string) (*twitg0.Result[string], error) {
	return relationsIDs(ctx, c, api.V11FriendsIds, userID, screenName, count, cursor)
}
