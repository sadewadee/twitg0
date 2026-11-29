package twitg0

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// relationsMutate posts a v1.1 relationship change (follow, block, mute and
// their opposites) and returns the account it was applied to.
func (c *Client) relationsMutate(ctx context.Context, endpoint string, form url.Values) (*User, error) {
	// The base headers pin the content type to JSON, which would mislabel
	// the form body.
	resp, _, err := c.post(ctx, endpoint, &call{Header: c.formHeaders(), Form: form})
	if err != nil {
		return nil, err
	}
	data := getMap(resp)
	if data == nil {
		return nil, newErr(ErrTwitter, "unexpected response to %s", endpoint[strings.LastIndex(endpoint, "/1.1/")+1:])
	}
	return newUser(c, buildUserData(data)), nil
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

// FollowUser follows a user and returns the followed account.
func (c *Client) FollowUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11CreateFriendships, relationsFriendshipForm(userID))
}

// UnfollowUser unfollows a user and returns the unfollowed account.
func (c *Client) UnfollowUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11DestroyFriendships, relationsFriendshipForm(userID))
}

// BlockUser blocks a user and returns the blocked account.
func (c *Client) BlockUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11CreateBlocks, url.Values{"user_id": {userID}})
}

// UnblockUser unblocks a user and returns the unblocked account.
func (c *Client) UnblockUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11DestroyBlocks, url.Values{"user_id": {userID}})
}

// MuteUser mutes a user and returns the muted account.
func (c *Client) MuteUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11CreateMutes, url.Values{"user_id": {userID}})
}

// UnmuteUser unmutes a user and returns the unmuted account.
func (c *Client) UnmuteUser(ctx context.Context, userID string) (*User, error) {
	return c.relationsMutate(ctx, v11DestroyMutes, url.Values{"user_id": {userID}})
}

// relationsTimeline reads one page of a GraphQL user timeline: followers,
// following, subscriptions, or - with an empty userID - the logged in
// account's muted / blocked accounts. A count of 0 asks for 20.
func (c *Client) relationsTimeline(ctx context.Context, endpoint, userID string, count int, cursor string) (*Result[*User], error) {
	count = blcCount(count, 20)
	v := vars{"count": count, "includePromotedContent": false}
	if userID != "" {
		v["userId"] = userID
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, endpoint, v, features, nil)
	if err != nil {
		return nil, err
	}

	// A protected (or suspended / deactivated) account answers with a bare
	// UserUnavailable and no timeline. An empty page would be
	// indistinguishable from an account that follows nobody.
	if getStr(resp, "data", "user", "result", "__typename") == "UserUnavailable" {
		return nil, newErr(ErrUserUnavailable, "%s", firstNonEmpty(
			getStr(resp, "data", "user", "result", "message"),
			"the account is protected, suspended or deactivated"))
	}

	var users []*User
	// X omits the bottom cursor on the last page; next then stays empty and
	// the walk ends.
	var next string
	for _, item := range findFirstSlice(resp, "entries") {
		id := getStr(item, "entryId")
		switch {
		case strings.HasPrefix(id, "user"):
			data := blcUserResult(item)
			// An entry without a result is an account hidden by the viewer's
			// "Quality Filter" setting; turning it off on X is the only way
			// to get those accounts listed.
			if data == nil || getStr(data, "__typename") == "UserUnavailable" {
				continue
			}
			users = append(users, newUser(c, data))
		case strings.HasPrefix(id, "cursor-bottom"):
			next = getStr(item, "content", "value")
		}
	}
	// X ignores count here the same way it does on timelines (70 users for a
	// requested 20 is normal); newResult keeps the surplus for Next.
	return newResult(users, count, next, "", func(ctx context.Context, cur string) (*Result[*User], error) {
		return c.relationsTimeline(ctx, endpoint, userID, count, cur)
	}), nil
}

// GetMutedUsers lists the accounts the logged in user has muted; a count of
// 0 asks for 20.
func (c *Client) GetMutedUsers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlMutedAccounts, "", count, cursor)
}

// GetBlockedUsers lists the accounts the logged in user has blocked; a count
// of 0 asks for 20.
func (c *Client) GetBlockedUsers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlBlockedAccounts, "", count, cursor)
}

// GetUserFollowers lists the followers of a user; a count of 0 asks for 20.
// It returns ErrUserUnavailable for a protected, suspended or deactivated
// account, like the other user timelines below.
func (c *Client) GetUserFollowers(ctx context.Context, userID string, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlFollowers, userID, count, cursor)
}

// GetUserVerifiedFollowers lists the verified followers of a user; a count
// of 0 asks for 20.
func (c *Client) GetUserVerifiedFollowers(ctx context.Context, userID string, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlBlueVerifiedFollowers, userID, count, cursor)
}

// GetUserFollowersYouKnow lists the followers of a user that the logged in
// account follows too; a count of 0 asks for 20.
func (c *Client) GetUserFollowersYouKnow(ctx context.Context, userID string, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlFollowersYouKnow, userID, count, cursor)
}

// GetUserFollowing lists the accounts a user follows; a count of 0 asks for
// 20.
func (c *Client) GetUserFollowing(ctx context.Context, userID string, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlFollowing, userID, count, cursor)
}

// GetUserSubscriptions lists the creators a user is subscribed to; a count
// of 0 asks for 20.
func (c *Client) GetUserSubscriptions(ctx context.Context, userID string, count int, cursor string) (*Result[*User], error) {
	return c.relationsTimeline(ctx, gqlUserCreatorSubscriptions, userID, count, cursor)
}

// GetLatestFriends lists the accounts a user follows, newest first. Give
// either userID or screenName; a count of 0 asks for 200, the maximum.
func (c *Client) GetLatestFriends(ctx context.Context, userID, screenName string, count int, cursor string) (*Result[*User], error) {
	// X retired the v1.1 friends/list endpoint (it 404s), so this goes
	// through the GraphQL Following timeline, resolving the screen name to
	// an id when needed.
	if userID == "" {
		if screenName == "" {
			return nil, fmt.Errorf("twitg0: a user id or a screen name is required")
		}
		u, err := c.GetUserByScreenName(ctx, screenName)
		if err != nil {
			return nil, err
		}
		userID = u.ID
	}
	return c.relationsTimeline(ctx, gqlFollowing, userID, blcCount(count, 200), cursor)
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
	if cur := getStr(resp, key); cur != "0" {
		return cur
	}
	return ""
}

// GetLatestFollowers lists the followers of a user, newest first. Give
// either userID or screenName (neither reads the logged in account); a
// count of 0 asks for 200, the maximum.
func (c *Client) GetLatestFollowers(ctx context.Context, userID, screenName string, count int, cursor string) (*Result[*User], error) {
	count = blcCount(count, 200)
	resp, _, err := c.get(ctx, v11FollowersList, &call{Query: relationsV11Query(userID, screenName, count, cursor)})
	if err != nil {
		return nil, err
	}
	var users []*User
	for _, u := range getSlice(resp, "users") {
		if data, ok := u.(map[string]any); ok {
			users = append(users, newUser(c, buildUserData(data)))
		}
	}
	return newResult(users, count, relationsV11Cursor(resp, "next_cursor"), relationsV11Cursor(resp, "previous_cursor"),
		func(ctx context.Context, cur string) (*Result[*User], error) {
			return c.GetLatestFollowers(ctx, userID, screenName, count, cur)
		}), nil
}

// relationsIDs reads one page of a v1.1 id list. The ids are strings like
// every other id of the package, although X sends them as numbers.
func (c *Client) relationsIDs(ctx context.Context, endpoint, userID, screenName string, count int, cursor string) (*Result[string], error) {
	count = blcCount(count, 5000)
	resp, _, err := c.get(ctx, endpoint, &call{Query: relationsV11Query(userID, screenName, count, cursor)})
	if err != nil {
		return nil, err
	}
	return newResult(getStrSlice(resp, "ids"), count, relationsV11Cursor(resp, "next_cursor"), relationsV11Cursor(resp, "previous_cursor"),
		func(ctx context.Context, cur string) (*Result[string], error) {
			return c.relationsIDs(ctx, endpoint, userID, screenName, count, cur)
		}), nil
}

// GetFollowersIDs lists the ids of the followers of a user. Give either
// userID or screenName; a count of 0 asks for 5000, the maximum.
func (c *Client) GetFollowersIDs(ctx context.Context, userID, screenName string, count int, cursor string) (*Result[string], error) {
	return c.relationsIDs(ctx, v11FollowersIds, userID, screenName, count, cursor)
}

// GetFriendsIDs lists the ids of the accounts a user follows. Give either
// userID or screenName; a count of 0 asks for 5000, the maximum.
func (c *Client) GetFriendsIDs(ctx context.Context, userID, screenName string, count int, cursor string) (*Result[string], error) {
	return c.relationsIDs(ctx, v11FriendsIds, userID, screenName, count, cursor)
}

// GetUserLists lists the lists a user owns or subscribes to. Unlike the
// logged in account's own lists, this reads anybody's public ones. A count
// of 0 asks for 100.
func (c *Client) GetUserLists(ctx context.Context, userID string, count int, cursor string) (*Result[*List], error) {
	count = blcCount(count, 100)
	v := vars{"userId": userID, "count": count}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := c.gqlGet(ctx, gqlCombinedLists, v, features, nil)
	if err != nil {
		return nil, err
	}
	var lists []*List
	var next string
	for _, entry := range findFirstSlice(resp, "entries") {
		if strings.HasPrefix(getStr(entry, "entryId"), "cursor-bottom") {
			next = getStr(entry, "content", "value")
			continue
		}
		// A list X did not resolve comes back as a shell with at most its
		// id; newList drops it, which costs the entry and not the rest of
		// the page.
		if l := newList(c, listInEntry(entry)); l != nil {
			lists = append(lists, l)
		}
	}
	// X treats count as a hint here too; newResult keeps the surplus.
	return newResult(lists, count, next, "", func(ctx context.Context, cur string) (*Result[*List], error) {
		return c.GetUserLists(ctx, userID, count, cur)
	}), nil
}
