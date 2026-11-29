package twitg0

import (
	"context"
	"fmt"
	"net/url"
	"unicode/utf8"
)

// ProfileUpdate selects the profile fields UpdateProfile changes. A nil
// field keeps its current value; a pointer to "" clears it.
type ProfileUpdate struct {
	Name        *string // display name, at most 50 characters
	Description *string // the bio
	Location    *string
	URL         *string // the website shown on the profile
}

const profileNameMaxLength = 50

// UpdateProfile updates the profile of the logged in account and returns
// the updated user.
func (c *Client) UpdateProfile(ctx context.Context, p ProfileUpdate) (*User, error) {
	// x.com always sends displayNameMaxLength alongside the edited fields;
	// without it the endpoint answers 200 and silently keeps the old profile.
	form := url.Values{"displayNameMaxLength": {fmt.Sprint(profileNameMaxLength)}}
	for key, val := range map[string]*string{
		"name": p.Name, "description": p.Description, "location": p.Location, "url": p.URL,
	} {
		if val != nil {
			form.Set(key, *val)
		}
	}
	if len(form) == 1 {
		return nil, fmt.Errorf("twitg0: nothing to update")
	}
	if p.Name != nil && utf8.RuneCountInString(*p.Name) > profileNameMaxLength {
		return nil, fmt.Errorf("twitg0: name must be at most %d characters", profileNameMaxLength)
	}
	// The base headers pin the content type to JSON, which would mislabel
	// this form body: X then parses no fields at all and answers 200 with
	// the profile untouched.
	resp, _, err := c.post(ctx, v11UpdateProfile, &call{Header: c.formHeaders(), Form: form})
	if err != nil {
		return nil, err
	}
	data := getMap(resp)
	if data == nil {
		return nil, newErr(ErrTwitter, "unexpected response to account/update_profile")
	}
	return newUser(c, buildUserData(data)), nil
}

// profileUserResult fetches a by-screen-name profile document and returns
// its user result (nil when X resolved the account but sent nothing).
func (c *Client) profileUserResult(ctx context.Context, endpoint string, variables vars) (map[string]any, error) {
	resp, _, err := c.gqlGet(ctx, endpoint, variables, nil, nil)
	if err != nil {
		return nil, err
	}
	// X answers an unresolvable handle with an entirely empty `data` and no
	// error, while a real account always comes back under
	// user_result_by_screen_name - even when the panel itself is empty.
	// Without this check a typo reads as "this account has nothing to show".
	if _, ok := getMap(resp, "data")["user_result_by_screen_name"]; !ok {
		return nil, newErr(ErrUserNotFound, "the user does not exist")
	}
	return getMap(resp, "data", "user_result_by_screen_name", "result"), nil
}

// GetAboutAccount fetches the "About this account" panel of a user. Keys
// include account_based_in (the country X believes the account operates
// from), created_country_accurate, location_accurate, source (the platform
// it signed up on) and username_changes with a count. The map is empty for
// accounts X has nothing to show for.
func (c *Client) GetAboutAccount(ctx context.Context, screenName string) (map[string]any, error) {
	result, err := c.profileUserResult(ctx, gqlAboutAccount, vars{"screenName": screenName})
	if err != nil {
		return nil, err
	}
	if about := getMap(result, "about_profile"); about != nil {
		return about, nil
	}
	return map[string]any{}, nil
}

// GetUserSpotlights fetches the spotlight modules pinned to a profile - the
// panels professional accounts can show above their timeline. It is empty
// for accounts that pin none.
func (c *Client) GetUserSpotlights(ctx context.Context, screenName string) ([]map[string]any, error) {
	result, err := c.profileUserResult(ctx, gqlProfileSpotlights, vars{"screen_name": screenName})
	if err != nil {
		return nil, err
	}
	modules := []map[string]any{}
	for _, m := range getSlice(result, "profilemodules", "v1") {
		if mm, ok := m.(map[string]any); ok {
			modules = append(modules, mm)
		}
	}
	return modules, nil
}
