// Package users looks up accounts and manages relations: follow, block and
// mute, followers and following, and the logged-in profile.
//
//	u, err := users.GetByScreenName(ctx, client, "golang")
//	_, err = u.Follow(ctx)
package users
