package twitg0

import (
	"context"
	"net/http"
)

// GuestClient talks to X without an account. It can read public profiles
// and tweets; everything else needs a logged-in Client.
//
//	guest, _ := twitg0.NewGuest()
//	if err := guest.Activate(ctx); err != nil { ... }
//	user, err := guest.GetUserByScreenName(ctx, "golang")
type GuestClient struct {
	// c carries the shared plumbing and parsers. Its session is logged out,
	// so the account-only checks in request stay off.
	c          *Client
	guestToken string
}

// NewGuest returns a GuestClient. Call Activate before making requests.
func NewGuest(opts ...Option) (*GuestClient, error) {
	// Guests only ever see the logged-out app, which carries its
	// transaction keys differently.
	s, err := newSession(guestUserAgent, true, opts)
	if err != nil {
		return nil, err
	}
	g := &GuestClient{c: &Client{session: s}}
	s.baseHeaders = g.headers
	return g, nil
}

func (g *GuestClient) headers() http.Header {
	s := g.c.session
	h := http.Header{}
	h.Set("Authorization", "Bearer "+s.token)
	h.Set("Content-Type", "application/json")
	h.Set("X-Twitter-Active-User", "yes")
	h.Set("Referer", "https://"+Domain)
	h.Set("User-Agent", s.userAgent)
	if s.language != "" {
		h.Set("Accept-Language", s.language)
		h.Set("X-Twitter-Client-Language", s.language)
	}
	s.mu.Lock()
	token := g.guestToken
	s.mu.Unlock()
	if token != "" {
		h.Set("X-Guest-Token", token)
	}
	return h
}

// Activate obtains a guest token. Tokens expire after a few hours; call
// Activate again when requests start failing with ErrForbidden.
func (g *GuestClient) Activate(ctx context.Context) error {
	h := g.headers()
	h.Del("X-Twitter-Active-User")
	h.Del("X-Guest-Token")
	resp, _, err := g.c.post(ctx, v11GuestActivate, &call{Header: h})
	if err != nil {
		return err
	}
	token := getStr(resp, "guest_token")
	if token == "" {
		return newErr(ErrTwitter, "guest activation returned no token")
	}
	g.c.mu.Lock()
	g.guestToken = token
	g.c.mu.Unlock()
	return nil
}

// GuestToken is the token obtained by Activate, or "".
func (g *GuestClient) GuestToken() string {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	return g.guestToken
}

// RefreshTransaction forces the x-client-transaction-id handshake to run
// again; see Client.RefreshTransaction.
func (g *GuestClient) RefreshTransaction() { g.c.RefreshTransaction() }

// GetUserByScreenName fetches a user by screen name.
func (g *GuestClient) GetUserByScreenName(ctx context.Context, screenName string) (*User, error) {
	return g.c.GetUserByScreenName(ctx, screenName)
}

// GetUserByID fetches a user by id.
func (g *GuestClient) GetUserByID(ctx context.Context, userID string) (*User, error) {
	return g.c.GetUserByID(ctx, userID)
}

// GetTweetByID fetches a single tweet. Unlike Client.GetTweetByID it does
// not load replies.
func (g *GuestClient) GetTweetByID(ctx context.Context, tweetID string) (*Tweet, error) {
	resp, _, err := g.c.gqlGet(ctx, gqlTweetResultByRestId,
		vars{"tweetId": tweetID, "withCommunity": false, "includePromotedContent": false, "withVoice": false},
		tweetResultByRestIdFeatures,
		vars{"fieldToggles": vars{"withArticleRichContentState": true, "withArticlePlainText": false, "withGrokAnalyze": false}})
	if err != nil {
		return nil, err
	}
	t := tweetFromData(g.c, resp)
	if t == nil {
		return nil, newErr(ErrTweetUnavailable, "tweet %s is not available", tweetID)
	}
	return t, nil
}

// GetUserTweets fetches a user's tweets. Guests only see the Tweets tab.
func (g *GuestClient) GetUserTweets(ctx context.Context, userID string, count int, cursor string) (*Result[*Tweet], error) {
	return g.c.GetUserTweets(ctx, userID, TweetTypeTweets, count, cursor)
}

// GetUserHighlightsTweets fetches the tweets a user highlighted.
func (g *GuestClient) GetUserHighlightsTweets(ctx context.Context, userID string, count int, cursor string) (*Result[*Tweet], error) {
	return g.c.GetUserHighlightsTweets(ctx, userID, count, cursor)
}
