package twitg0

import "context"

// GetUserByScreenName fetches a user by screen name (without the @).
func (c *Client) GetUserByScreenName(ctx context.Context, screenName string) (*User, error) {
	resp, _, err := c.gqlGet(ctx, gqlUserByScreenName,
		vars{"screen_name": screenName, "withSafetyModeUserFields": false},
		userFeatures,
		vars{"fieldToggles": vars{"withAuxiliaryUserLabels": false}})
	if err != nil {
		return nil, err
	}
	data := getMap(resp, "data", "user", "result")
	if len(data) == 0 {
		return nil, newErr(ErrUserNotFound, "the user %q does not exist", screenName)
	}
	return c.userOrUnavailable(data)
}

// GetUserByID fetches a user by id.
func (c *Client) GetUserByID(ctx context.Context, userID string) (*User, error) {
	resp, _, err := c.gqlGet(ctx, gqlUserByRestId,
		vars{"userId": userID, "withSafetyModeUserFields": true}, userFeatures, nil)
	if err != nil {
		return nil, err
	}
	data := getMap(resp, "data", "user", "result")
	if data == nil {
		return nil, newErr(ErrUserNotFound, "invalid user id: %s", userID)
	}
	return c.userOrUnavailable(data)
}

func (c *Client) userOrUnavailable(data map[string]any) (*User, error) {
	if getStr(data, "__typename") == "UserUnavailable" {
		return nil, newErr(ErrUserUnavailable, "%s", getStr(data, "message"))
	}
	return newUser(c, data), nil
}
