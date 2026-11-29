package twitg0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
)

// Domain is the host the client talks to.
const Domain = api.Domain

// Token is the public bearer token of the x.com web client.
const Token = api.Token

func init() {
	core.Register(func(c any) *core.Session {
		if cl, ok := c.(*Client); ok && cl != nil {
			return cl.s
		}
		return nil
	})
}

// Client is an X client, logged in with cookies (New) or a guest (NewGuest).
// It is safe for concurrent use.
type Client struct {
	s *core.Session
}

// New returns a Client. Call SetCookies or LoadCookies before making
// requests.
func New(opts ...Option) (*Client, error) {
	s, err := core.NewSession(false, opts)
	if err != nil {
		return nil, err
	}
	return &Client{s: s}, nil
}

// NewGuest returns a Client that talks to X without an account. It can read
// public profiles and tweets; everything else needs cookies. Call Activate
// before making requests.
//
//	guest, _ := twitg0.NewGuest()
//	if err := guest.Activate(ctx); err != nil { ... }
//	user, err := users.GetByScreenName(ctx, guest, "golang")
func NewGuest(opts ...Option) (*Client, error) {
	s, err := core.NewSession(true, opts)
	if err != nil {
		return nil, err
	}
	return &Client{s: s}, nil
}

// IsGuest reports whether the client was made with NewGuest.
func (c *Client) IsGuest() bool { return c.s.IsGuest() }

// Activate obtains a guest token for a guest client. Tokens expire after a
// few hours; call Activate again when requests start failing with
// ErrForbidden.
func (c *Client) Activate(ctx context.Context) error { return c.s.Activate(ctx) }

// GuestToken is the token obtained by Activate, or "".
func (c *Client) GuestToken() string { return c.s.GuestToken() }

// Cookies returns a copy of the session cookies.
func (c *Client) Cookies() map[string]string { return c.s.Cookies() }

// SetCookies adds cookies to the session; auth_token and ct0 are enough to
// authenticate. Existing cookies with other names are kept - use
// ClearCookies first when switching accounts.
func (c *Client) SetCookies(cookies map[string]string) { c.s.SetCookies(cookies) }

// ClearCookies drops every cookie, logging the client out locally.
func (c *Client) ClearCookies() { c.s.ClearCookies() }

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
//
// A session file written by SaveSession is accepted too; its cookies are
// returned.
func ParseCookies(data []byte) (map[string]string, error) {
	var flat map[string]string
	if err := json.Unmarshal(data, &flat); err == nil {
		return flat, nil
	}
	var st struct {
		Cookies map[string]string `json:"cookies"`
	}
	if err := json.Unmarshal(data, &st); err == nil && st.Cookies != nil {
		return st.Cookies, nil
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
func (c *Client) SetDelegateAccount(userID string) { c.s.SetActAs(userID) }

// UserID returns the id of the authenticated account.
func (c *Client) UserID(ctx context.Context) (string, error) { return c.s.UserID(ctx) }

// IsLoggedIn reports whether X still accepts the session cookies. A locked
// or suspended account reads false as well. Transport failures are returned
// as errors, since they say nothing about the session.
func (c *Client) IsLoggedIn(ctx context.Context) (bool, error) { return c.s.IsLoggedIn(ctx) }

// Logout ends the session on X's side.
func (c *Client) Logout(ctx context.Context) error { return c.s.Logout(ctx) }

// RefreshTransaction forces the x-client-transaction-id handshake to run
// again on the next request. The keys behind that header come from an app
// bundle X rotates every few days; a long-running process that starts
// seeing sporadic 404s should call this.
func (c *Client) RefreshTransaction() { c.s.RefreshTransaction() }

// Proxy returns the proxy URL the client was configured with, or "".
func (c *Client) Proxy() string { return c.s.Proxy() }

// SetProxy switches the proxy for subsequent requests; "" goes direct
// (still honouring HTTPS_PROXY from the environment). It fails when the
// client was given its own transport with WithHTTPClient - configure the
// proxy on that transport instead.
func (c *Client) SetProxy(proxyURL string) error { return c.s.SetProxy(proxyURL) }

// RateLimitRemaining is the number of requests left in the current window,
// as reported by the last response. ok is false when X did not say.
func (c *Client) RateLimitRemaining() (n int, ok bool) { return c.s.RateLimitRemaining() }

// RateLimitReset is the unix time at which the current window resets, as
// reported by the last response.
func (c *Client) RateLimitReset() (unix int, ok bool) { return c.s.RateLimitReset() }

// Unlock unlocks a locked account by solving the captcha on
// x.com/account/access with the solver set by captcha.Use. Without one it
// returns ErrNoCaptchaSolver. With a solver set, a call answered "account
// locked" unlocks the account on its own and is made again.
func (c *Client) Unlock(ctx context.Context) error { return c.s.Unlock(ctx) }
