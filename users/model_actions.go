package users

import (
	"context"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
)

// Shortcuts on User for the calls in this package that take a user id.

func (u *User) attached() (*twitg0.Client, error) {
	if u == nil || u.client == nil {
		return nil, twitg0.ErrDetached
	}
	return u.client, nil
}

// userAction runs one of the relation mutations for this user and returns
// the account as X describes it afterwards.
func (u *User) userAction(ctx context.Context, do func(context.Context, *twitg0.Client, string) (*User, error)) (*User, error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return do(ctx, c, u.ID)
}

// Follow follows the user, see Follow.
func (u *User) Follow(ctx context.Context) (*User, error) { return u.userAction(ctx, Follow) }

// Unfollow unfollows the user, see Unfollow.
func (u *User) Unfollow(ctx context.Context) (*User, error) { return u.userAction(ctx, Unfollow) }

// Block blocks the user, see Block.
func (u *User) Block(ctx context.Context) (*User, error) { return u.userAction(ctx, Block) }

// Unblock unblocks the user, see Unblock.
func (u *User) Unblock(ctx context.Context) (*User, error) { return u.userAction(ctx, Unblock) }

// Mute mutes the user, see Mute.
func (u *User) Mute(ctx context.Context) (*User, error) { return u.userAction(ctx, Mute) }

// Unmute unmutes the user, see Unmute.
func (u *User) Unmute(ctx context.Context) (*User, error) { return u.userAction(ctx, Unmute) }

// userListCount is the page size of the user-list shortcuts when count is
// not set (twifork's `count: int = 20`).
const userListCount = 20

// userList runs one of the paginated user-list queries for this user.
func (u *User) userList(ctx context.Context, count int, do func(context.Context, *twitg0.Client, string, int, string) (*twitg0.Result[*User], error)) (*twitg0.Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return do(ctx, c, u.ID, core.CountOr(count, userListCount), "")
}

// GetFollowers returns the user's followers; count defaults to 20.
func (u *User) GetFollowers(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowers)
}

// GetVerifiedFollowers returns the user's verified followers; count
// defaults to 20.
func (u *User) GetVerifiedFollowers(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetVerifiedFollowers)
}

// GetFollowersYouKnow returns the followers of the user that the
// authenticated account follows; count defaults to 20.
func (u *User) GetFollowersYouKnow(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowersYouKnow)
}

// GetFollowing returns the accounts the user follows; count defaults to 20.
func (u *User) GetFollowing(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetFollowing)
}

// GetSubscriptions returns the creators the user subscribes to; count
// defaults to 20.
func (u *User) GetSubscriptions(ctx context.Context, count int) (*twitg0.Result[*User], error) {
	return u.userList(ctx, count, GetSubscriptions)
}

// GetLatestFollowers returns the user's followers, newest first; see
// GetLatestFollowers for count.
func (u *User) GetLatestFollowers(ctx context.Context, count int, cursor string) (*twitg0.Result[*User], error) {
	c, err := u.attached()
	if err != nil {
		return nil, err
	}
	return GetLatestFollowers(ctx, c, u.ID, "", count, cursor)
}

// GetLatestFriends returns the accounts the user follows, newest first; see
// GetLatestFriends for count.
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
