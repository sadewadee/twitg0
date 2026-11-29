package twitg0

import (
	"context"
	"errors"
)

// Shortcuts on User and Tweet for the calls that take their id. Each is the
// Client method of the similar name applied to this object.

var errDetached = errors.New("twitg0: this object is not attached to a client")

func (u *User) attached() (*Client, error) {
	if u == nil || u.client == nil {
		return nil, errDetached
	}
	return u.client, nil
}

// userAction runs one of the relation mutations for this user and returns
// the account as X describes it afterwards.
func (u *User) userAction(ctx context.Context, do func(*Client, context.Context, string) (*User, error)) (*User, error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return do(c, ctx, u.ID)
}

// Follow follows the user, see Client.FollowUser.
func (u *User) Follow(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).FollowUser)
}

// Unfollow unfollows the user, see Client.UnfollowUser.
func (u *User) Unfollow(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).UnfollowUser)
}

// Block blocks the user, see Client.BlockUser.
func (u *User) Block(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).BlockUser)
}

// Unblock unblocks the user, see Client.UnblockUser.
func (u *User) Unblock(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).UnblockUser)
}

// Mute mutes the user, see Client.MuteUser.
func (u *User) Mute(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).MuteUser)
}

// Unmute unmutes the user, see Client.UnmuteUser.
func (u *User) Unmute(ctx context.Context) (*User, error) {
	return u.userAction(ctx, (*Client).UnmuteUser)
}

// userListCount is the page size of the user-list shortcuts when count is
// not set.
const userListCount = 20

// userList runs one of the paginated user-list queries for this user.
func (u *User) userList(ctx context.Context, count int, do func(*Client, context.Context, string, int, string) (*Result[*User], error)) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = userListCount
	}
	return do(c, ctx, u.ID, count, "")
}

// GetFollowers returns the user's followers; count defaults to 20.
func (u *User) GetFollowers(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowers)
}

// GetVerifiedFollowers returns the user's verified followers; count
// defaults to 20.
func (u *User) GetVerifiedFollowers(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserVerifiedFollowers)
}

// GetFollowersYouKnow returns the followers of the user that the
// authenticated account follows; count defaults to 20.
func (u *User) GetFollowersYouKnow(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowersYouKnow)
}

// GetFollowing returns the accounts the user follows; count defaults to 20.
func (u *User) GetFollowing(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowing)
}

// GetSubscriptions returns the creators the user subscribes to; count
// defaults to 20.
func (u *User) GetSubscriptions(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserSubscriptions)
}

// GetLatestFollowers returns the user's followers, newest first; see
// Client.GetLatestFollowers for count.
func (u *User) GetLatestFollowers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.GetLatestFollowers(ctx, u.ID, "", count, cursor)
}

// GetLatestFriends returns the accounts the user follows, newest first; see
// Client.GetLatestFriends for count.
func (u *User) GetLatestFriends(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.GetLatestFriends(ctx, u.ID, "", count, cursor)
}

// SendDM sends the user a direct message; opts may be nil.
func (u *User) SendDM(ctx context.Context, text string, opts *SendDMOptions) (*Message, error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.SendDM(ctx, u.ID, text, opts)
}

// GetDMHistory returns the direct messages exchanged with the user.
func (u *User) GetDMHistory(ctx context.Context, maxID string) (*Result[*Message], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.GetDMHistory(ctx, u.ID, maxID)
}

// Update refreshes the user in place.
func (u *User) Update(ctx context.Context) error {
	c, err := u.attached()
	if err != nil {
		return err
	}
	fresh, err := c.GetUserByID(ctx, u.ID)
	if err != nil {
		return err
	}
	*u = *fresh
	return nil
}

// Bookmark bookmarks the tweet; folderID may be "".
func (t *Tweet) Bookmark(ctx context.Context, folderID string) error {
	if t == nil || t.client == nil {
		return errDetached
	}
	return t.client.BookmarkTweet(ctx, t.ID, folderID)
}

// DeleteBookmark removes the tweet from the bookmarks.
func (t *Tweet) DeleteBookmark(ctx context.Context) error {
	if t == nil || t.client == nil {
		return errDetached
	}
	return t.client.DeleteBookmark(ctx, t.ID)
}
