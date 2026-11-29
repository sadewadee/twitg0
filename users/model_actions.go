package users

import (
	"context"

	"github.com/sadewadee/twitg0"
)

// Shortcuts on User for the calls in this package that take a user id.

func (u *User) attached() (*twitg0.Client, error) {
	if u == nil || u.client == nil {
		return nil, twitg0.ErrDetached
	}
	return u.client, nil
}

// userAction runs one of the relation mutations for this user.
func (u *User) userAction(ctx context.Context, do func(context.Context, *twitg0.Client, string) (*User, error)) error {
	c, err := u.attached()
	if err != nil {
		return err
	}
	_, err = do(ctx, c, u.ID)
	return err
}

// Follow follows the user.
func (u *User) Follow(ctx context.Context) error { return u.userAction(ctx, Follow) }

// Unfollow unfollows the user.
func (u *User) Unfollow(ctx context.Context) error { return u.userAction(ctx, Unfollow) }

// Block blocks the user.
func (u *User) Block(ctx context.Context) error { return u.userAction(ctx, Block) }

// Unblock unblocks the user.
func (u *User) Unblock(ctx context.Context) error { return u.userAction(ctx, Unblock) }

// Mute mutes the user.
func (u *User) Mute(ctx context.Context) error { return u.userAction(ctx, Mute) }

// Unmute unmutes the user.
func (u *User) Unmute(ctx context.Context) error { return u.userAction(ctx, Unmute) }

// userList runs one of the paginated user-list queries for this user.
func (u *User) userList(ctx context.Context, count int, do func(context.Context, *twitg0.Client, string, int, string) (*twitg0.Result[*User], error)) (*twitg0.Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return do(ctx, c, u.ID, count, "")
}

// GetFollowers returns the user's followers.
func (u *User) GetFollowers(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowers)
}

// GetVerifiedFollowers returns the user's verified followers.
func (u *User) GetVerifiedFollowers(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetVerifiedFollowers)
}

// GetFollowersYouKnow returns the followers of the user that the
// authenticated account follows.
func (u *User) GetFollowersYouKnow(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowersYouKnow)
}

// GetFollowing returns the accounts the user follows.
func (u *User) GetFollowing(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowing)
}

// GetSubscriptions returns the creators the user subscribes to.
func (u *User) GetSubscriptions(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetSubscriptions)
}

// GetLatestFollowers returns the user's followers, newest first.
func (u *User) GetLatestFollowers(ctx context.Context, count int, cursor string) (*twitg0.Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return GetLatestFollowers(ctx, c, u.ID, "", count, cursor)
}

// GetLatestFriends returns the accounts the user follows, newest first.
func (u *User) GetLatestFriends(ctx context.Context, count int, cursor string) (*twitg0.Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return GetLatestFriends(ctx, c, u.ID, "", count, cursor)
}

// Update refreshes the user in place.
func (u *User) Update(ctx context.Context) error {
	c, err := u.attached()
	if err != nil {
		return err
	}
	fresh, err := GetByID(ctx, c, u.ID)
	if err != nil {
		return err
	}
	*u = *fresh
	return nil
}
