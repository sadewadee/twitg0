package users

import (
	"context"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// GetByScreenName fetches a user by screen name (without the @).
func GetByScreenName(ctx context.Context, c *twitg0.Client, screenName string) (*User, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLUserByScreenName,
		core.Vars{"screen_name": screenName, "withSafetyModeUserFields": false},
		api.UserFeatures,
		core.Vars{"fieldToggles": core.Vars{"withAuxiliaryUserLabels": false}})
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp, "data", "user", "result")
	if len(data) == 0 {
		return nil, core.NewErr(twitg0.ErrUserNotFound, "the user %q does not exist", screenName)
	}
	return userOrUnavailable(c, data)
}

// GetByID fetches a user by id.
func GetByID(ctx context.Context, c *twitg0.Client, userID string) (*User, error) {
	resp, _, err := core.From(c).GQLGet(ctx, api.GQLUserByRestId,
		core.Vars{"userId": userID, "withSafetyModeUserFields": true}, api.UserFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := jsonx.Map(resp, "data", "user", "result")
	if data == nil {
		return nil, core.NewErr(twitg0.ErrUserNotFound, "invalid user id: %s", userID)
	}
	return userOrUnavailable(c, data)
}

func userOrUnavailable(c *twitg0.Client, data map[string]any) (*User, error) {
	if jsonx.Str(data, "__typename") == "UserUnavailable" {
		return nil, core.NewErr(twitg0.ErrUserUnavailable, "%s", jsonx.Str(data, "message"))
	}
	return Parse(c, data), nil
}

// Me returns the authenticated account.
func Me(ctx context.Context, c *twitg0.Client) (*User, error) {
	id, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	return GetByID(ctx, c, id)
}
