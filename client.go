// Package twitg0 is an X (Twitter) client that talks to the same internal
// API the web app uses - no API key required. It is a Go port of twifork
// (itself a maintained fork of twikit).
//
// Authenticate with cookies exported from a browser session; X has retired
// the password login flow for plain HTTP clients.
//
//	client, _ := twitg0.New()
//	client.SetCookies(map[string]string{"auth_token": "...", "ct0": "..."})
//	tweets, err := client.SearchTweet(ctx, "golang", twitg0.SearchLatest, 20, "")
package twitg0

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
)

// Client is a logged-in X client. It is safe for concurrent use.
type Client struct {
	*session

	userID string  // memoised id of the authenticated account
	actAs  string  // delegated account id, see SetDelegateAccount
	spaces *Spaces // lazily built by Spaces()
}

// New returns a Client. Call SetCookies or LoadCookies before making
// requests.
func New(opts ...Option) (*Client, error) {
	s, err := newSession(defaultUserAgent, false, opts)
	if err != nil {
		return nil, err
	}
	c := &Client{session: s}
	s.loggedIn = true
	s.baseHeaders = c.headers
	return c, nil
}

// headers are the base headers for API requests.
func (c *Client) headers() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+c.token)
	h.Set("Content-Type", "application/json")
	h.Set("X-Twitter-Auth-Type", "OAuth2Session")
	h.Set("X-Twitter-Active-User", "yes")
	h.Set("Referer", "https://"+Domain+"/")
	h.Set("User-Agent", c.userAgent)
	if c.language != "" {
		h.Set("Accept-Language", c.language)
		h.Set("X-Twitter-Client-Language", c.language)
	}
	if ct0 := c.cookie("ct0"); ct0 != "" {
		h.Set("X-Csrf-Token", ct0)
	}
	c.mu.Lock()
	actAs := c.actAs
	c.mu.Unlock()
	if actAs != "" {
		h.Set("X-Act-As-User-Id", actAs)
	}
	return h
}

// formHeaders are the base headers with a urlencoded content type, for the
// v1.1 endpoints that take a form body.
func (c *Client) formHeaders() http.Header {
	h := c.headers()
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	return h
}

// Cookies returns a copy of the session cookies.
func (c *Client) Cookies() map[string]string { return c.cookieSnapshot() }

// SetCookies adds cookies to the session; auth_token and ct0 are enough to
// authenticate. Existing cookies with other names are kept - use
// ClearCookies first when switching accounts.
func (c *Client) SetCookies(cookies map[string]string) {
	for k, v := range cookies {
		c.setCookie(k, v)
	}
	// Without a ct0 the first write request answers 403 code 353. X also
	// validates the shape: a self-generated value only passes at exactly
	// 32 hex characters.
	if c.cookie("ct0") == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		c.setCookie("ct0", hex.EncodeToString(b))
	}
	// The memoised account and the transaction keys both belong to the
	// previous session.
	c.mu.Lock()
	c.userID = ""
	c.spaces = nil
	c.mu.Unlock()
	c.tx.Reset()
}

// ClearCookies drops every cookie, logging the client out locally.
func (c *Client) ClearCookies() {
	c.restoreCookies(nil)
	c.mu.Lock()
	c.userID = ""
	c.spaces = nil
	c.mu.Unlock()
	c.tx.Reset()
}

// SaveCookies writes the cookies to path as a JSON object.
func (c *Client) SaveCookies(path string) error {
	b, err := json.Marshal(c.Cookies())
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// LoadCookies reads cookies from a JSON file. Both a flat {"name": "value"}
// object and a browser / Playwright / EditThisCookie export (a list of
// objects with "name" and "value") are accepted.
func (c *Client) LoadCookies(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	cookies, err := ParseCookies(b)
	if err != nil {
		return fmt.Errorf("twitg0: %s: %w", path, err)
	}
	c.SetCookies(cookies)
	return nil
}

// ParseCookies decodes a cookie export: a flat JSON object or a list of
// {"name": ..., "value": ...} objects.
func ParseCookies(data []byte) (map[string]string, error) {
	var flat map[string]string
	if err := json.Unmarshal(data, &flat); err == nil {
		return flat, nil
	}
	var list []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("cookies must be a JSON object or a list of {name, value} objects")
	}
	out := make(map[string]string, len(list))
	for _, c := range list {
		if c.Name != "" {
			out[c.Name] = c.Value
		}
	}
	return out, nil
}

// SetDelegateAccount makes the client act as another account it has
// delegate access to; pass "" to clear. X only honours delegation on part
// of its API - endpoints that refuse it answer 403 with code 90.
func (c *Client) SetDelegateAccount(userID string) {
	c.mu.Lock()
	c.actAs = userID
	c.mu.Unlock()
}

// UserID returns the id of the authenticated account.
func (c *Client) UserID(ctx context.Context) (string, error) {
	c.mu.Lock()
	id := c.userID
	c.mu.Unlock()
	if id != "" {
		return id, nil
	}
	data, _, err := c.get(ctx, v11Settings, nil)
	if err != nil {
		return "", err
	}
	u, err := c.GetUserByScreenName(ctx, getStr(data, "screen_name"))
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.userID = u.ID
	c.mu.Unlock()
	return u.ID, nil
}

// Me returns the authenticated account.
func (c *Client) Me(ctx context.Context) (*User, error) {
	id, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	return c.GetUserByID(ctx, id)
}

// IsLoggedIn reports whether X still accepts the session cookies. A locked
// or suspended account reads false as well. Transport failures are returned
// as errors, since they say nothing about the session.
func (c *Client) IsLoggedIn(ctx context.Context) (bool, error) {
	data, _, err := c.get(ctx, v11Settings, nil)
	if err != nil {
		for _, kind := range []error{ErrUnauthorized, ErrForbidden, ErrAccountLocked, ErrAccountSuspended, ErrClientTransaction} {
			if errors.Is(err, kind) {
				return false, nil
			}
		}
		return false, err
	}
	// A 200 that is not JSON is a Cloudflare interstitial, most often.
	return getStr(data, "screen_name") != "", nil
}

// Logout ends the session on X's side.
func (c *Client) Logout(ctx context.Context) error {
	_, _, err := c.post(ctx, v11AccountLogout, nil)
	return err
}
