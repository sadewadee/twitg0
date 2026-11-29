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

// userAction runs one of the relation mutations for this user.
func (u *User) userAction(ctx context.Context, do func(*Client, context.Context, string) (*User, error)) error {
	c, err := u.attached()
	if err != nil {
		return err
	}
	_, err = do(c, ctx, u.ID)
	return err
}

// Follow follows the user.
func (u *User) Follow(ctx context.Context) error { return u.userAction(ctx, (*Client).FollowUser) }

// Unfollow unfollows the user.
func (u *User) Unfollow(ctx context.Context) error { return u.userAction(ctx, (*Client).UnfollowUser) }

// Block blocks the user.
func (u *User) Block(ctx context.Context) error { return u.userAction(ctx, (*Client).BlockUser) }

// Unblock unblocks the user.
func (u *User) Unblock(ctx context.Context) error { return u.userAction(ctx, (*Client).UnblockUser) }

// Mute mutes the user.
func (u *User) Mute(ctx context.Context) error { return u.userAction(ctx, (*Client).MuteUser) }

// Unmute unmutes the user.
func (u *User) Unmute(ctx context.Context) error { return u.userAction(ctx, (*Client).UnmuteUser) }

// userList runs one of the paginated user-list queries for this user.
func (u *User) userList(ctx context.Context, count int, do func(*Client, context.Context, string, int, string) (*Result[*User], error)) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return do(c, ctx, u.ID, count, "")
}

// GetFollowers returns the user's followers.
func (u *User) GetFollowers(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowers)
}

// GetVerifiedFollowers returns the user's verified followers.
func (u *User) GetVerifiedFollowers(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserVerifiedFollowers)
}

// GetFollowersYouKnow returns the followers of the user that the
// authenticated account follows.
func (u *User) GetFollowersYouKnow(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowersYouKnow)
}

// GetFollowing returns the accounts the user follows.
func (u *User) GetFollowing(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserFollowing)
}

// GetSubscriptions returns the creators the user subscribes to.
func (u *User) GetSubscriptions(ctx context.Context, count int) (*Result[*User], error) {
	return u.userList(ctx, count, (*Client).GetUserSubscriptions)
}

// GetLatestFollowers returns the user's followers, newest first.
func (u *User) GetLatestFollowers(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.GetLatestFollowers(ctx, u.ID, "", count, cursor)
}

// GetLatestFriends returns the accounts the user follows, newest first.
func (u *User) GetLatestFriends(ctx context.Context, count int, cursor string) (*Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.GetLatestFriends(ctx, u.ID, "", count, cursor)
}

// SendDM sends the user a direct message; mediaID and replyTo may be "".
func (u *User) SendDM(ctx context.Context, text, mediaID, replyTo string) (*Message, error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return c.SendDM(ctx, u.ID, text, mediaID, replyTo)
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
