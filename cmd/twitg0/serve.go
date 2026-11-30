package main

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/search"
	"github.com/sadewadee/twitg0/spaces"
	"github.com/sadewadee/twitg0/timelines"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// openapiSpec documents every route under /v1; TestSpecCoversRoutes keeps
// the two in step.
//
//go:embed openapi.yaml
var openapiSpec []byte

// swaggerUIVersion pins the Swagger UI the /docs page loads from unpkg.
const swaggerUIVersion = "5.17.14"

// apiRoutes are the routes the spec must describe, as "METHOD path" in
// OpenAPI's {param} syntax, which is also net/http's.
var apiRoutes = []string{
	"GET /v1/users/{screen_name}",
	"GET /v1/users/{screen_name}/tweets",
	"GET /v1/tweets/{id}",
	"GET /v1/search/tweets",
	"GET /v1/search/users",
	"GET /v1/spaces/search",
	"GET /v1/spaces/{id}",
	"GET /v1/spaces/{id}/stream",
}

// server is the HTTP bridge `twitg0 serve` runs: a small REST API over one
// Client, for programs that are not written in Go.
type server struct {
	pool    *twitg0.Pool
	timeout time.Duration
	token   string

	activateMu sync.Mutex
}

// errNeedsLogin is returned for calls X only answers for a logged-in
// account when the server runs as a guest.
var errNeedsLogin = errors.New("this call needs a logged-in session: start the server with --account, --session or --cookies")

// badRequest is a problem with the request's own parameters.
type badRequest struct{ msg string }

func (e badRequest) Error() string { return e.msg }

func serve(ctx context.Context, pool *twitg0.Pool, addr, token string, timeout time.Duration, errOut io.Writer) error {
	s := &server{pool: pool, timeout: timeout, token: token}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	base := "http://" + ln.Addr().String()
	fmt.Fprintf(errOut, "twitg0 %s serving on %s (docs: %s/docs)\n", currentVersion(), base, base)
	if host, _, _ := net.SplitHostPort(ln.Addr().String()); token == "" && !net.ParseIP(host).IsLoopback() {
		fmt.Fprintln(errOut, "warning: listening beyond this machine without --token; anyone who can reach it uses your X account")
	}
	hs := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(shutdown)
	}()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs", http.StatusFound)
	})
	mux.HandleFunc("GET /docs", s.docs)
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Write(openapiSpec)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		type account struct {
			Name         string     `json:"name"`
			Guest        bool       `json:"guest"`
			PausedUntil  *time.Time `json:"paused_until,omitempty"`
			OutOfService bool       `json:"out_of_service,omitempty"`
			Error        string     `json:"error,omitempty"`
		}
		var accounts []account
		available := 0
		for _, a := range s.pool.Accounts() {
			acc := account{Name: a.Name, Guest: a.Client.IsGuest(), PausedUntil: timePtr(a.PausedUntil), OutOfService: a.OutOfService}
			if a.Err != nil {
				acc.Error = a.Err.Error()
			}
			if a.PausedUntil.IsZero() && !a.OutOfService {
				available++
			}
			accounts = append(accounts, acc)
		}
		status := "ok"
		if available == 0 {
			status = "degraded"
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": status, "version": currentVersion(), "accounts": accounts})
	})
	handlers := map[string]func(context.Context, *twitg0.Client, *http.Request) (any, error){
		"GET /v1/users/{screen_name}":        s.getUser,
		"GET /v1/users/{screen_name}/tweets": s.getUserTweets,
		"GET /v1/tweets/{id}":                s.getTweet,
		"GET /v1/search/tweets":              s.searchTweets,
		"GET /v1/search/users":               s.searchUsers,
		"GET /v1/spaces/search":              s.searchSpaces,
		"GET /v1/spaces/{id}":                s.getSpace,
		"GET /v1/spaces/{id}/stream":         s.getSpaceStream,
	}
	for _, route := range apiRoutes {
		mux.Handle(route, s.api(handlers[route]))
	}
	return mux
}

// api wraps a handler with the bearer token check, the per-request timeout
// and the error mapping.
func (s *server) api(h func(context.Context, *twitg0.Client, *http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token != "" {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="twitg0"`)
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or wrong bearer token", 0)
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
		defer cancel()
		var v any
		err := s.pool.Do(ctx, func(c *twitg0.Client) error {
			var err error
			v, err = s.withGuestRetry(ctx, c, func() (any, error) { return h(ctx, c, r) })
			return err
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	})
}

// withGuestRetry runs call once more after a fresh guest activation when a
// guest token has expired; X answers an expired one with 401 or 403.
func (s *server) withGuestRetry(ctx context.Context, c *twitg0.Client, call func() (any, error)) (any, error) {
	v, err := call()
	if err == nil || !c.IsGuest() || !(errors.Is(err, twitg0.ErrForbidden) || errors.Is(err, twitg0.ErrUnauthorized)) {
		return v, err
	}
	s.activateMu.Lock()
	aerr := c.Activate(ctx)
	s.activateMu.Unlock()
	if aerr != nil {
		return nil, err
	}
	return call()
}

func (s *server) fail(w http.ResponseWriter, err error) {
	var br badRequest
	var apiErr *twitg0.APIError
	switch {
	case errors.As(err, &br):
		writeError(w, http.StatusBadRequest, "bad_request", br.msg, 0)
	case errors.Is(err, errNeedsLogin):
		writeError(w, http.StatusForbidden, "login_required", err.Error(), 0)
	case errors.Is(err, twitg0.ErrUserNotFound), errors.Is(err, twitg0.ErrUserUnavailable),
		errors.Is(err, twitg0.ErrTweetUnavailable), errors.Is(err, twitg0.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), 0)
	case errors.Is(err, twitg0.ErrAutomated):
		writeError(w, http.StatusTooManyRequests, "action_blocked",
			"X judged the server's activity automated; slow down: "+err.Error(), 0)
	case errors.Is(err, twitg0.ErrTooManyRequests):
		retry := 0
		if errors.As(err, &apiErr) {
			if reset := apiErr.RateLimitReset(); reset > 0 {
				retry = max(1, int(reset-time.Now().Unix()))
			}
		}
		if retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
		}
		writeError(w, http.StatusTooManyRequests, "rate_limited", err.Error(), retry)
	case errors.Is(err, twitg0.ErrUnauthorized), errors.Is(err, twitg0.ErrInvalidSession),
		errors.Is(err, twitg0.ErrAccountLocked), errors.Is(err, twitg0.ErrAccountSuspended):
		writeError(w, http.StatusServiceUnavailable, "session_unusable",
			"X rejected the server's session: "+err.Error(), 0)
	case errors.Is(err, twitg0.ErrProtected), errors.Is(err, twitg0.ErrCannotDM),
		errors.Is(err, twitg0.ErrReplyRestricted), errors.Is(err, twitg0.ErrAlreadyDone):
		writeError(w, http.StatusForbidden, "forbidden", err.Error(), 0)
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "timeout", "X did not answer in time", 0)
	default:
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error(), 0)
	}
}

func (s *server) getUser(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	u, err := users.GetByScreenName(ctx, c, strings.TrimPrefix(r.PathValue("screen_name"), "@"))
	if err != nil {
		return nil, err
	}
	return toUser(u, wantRaw(r)), nil
}

func (s *server) getUserTweets(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	count, err := countParam(r)
	if err != nil {
		return nil, err
	}
	u, err := users.GetByScreenName(ctx, c, strings.TrimPrefix(r.PathValue("screen_name"), "@"))
	if err != nil {
		return nil, err
	}
	page, err := timelines.GetUserTweets(ctx, c, u.ID, timelines.TweetTypeTweets, count, r.URL.Query().Get("cursor"))
	if err != nil {
		return nil, err
	}
	return tweetPage(page, wantRaw(r)), nil
}

func (s *server) getTweet(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	id := r.PathValue("id")
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return nil, badRequest{"id must be a numeric tweet id"}
	}
	t, err := tweets.GetByID(ctx, c, id, "")
	if err != nil {
		return nil, err
	}
	return toTweet(t, wantRaw(r)), nil
}

func (s *server) searchTweets(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	q, count, err := searchParams(r)
	if err != nil {
		return nil, err
	}
	product := search.Latest
	switch p := r.URL.Query().Get("product"); p {
	case "", "latest":
	case "top":
		product = search.Top
	case "media":
		product = search.Media
	default:
		return nil, badRequest{"product must be latest, top or media"}
	}
	if c.IsGuest() {
		return nil, errNeedsLogin
	}
	f, filtered, err := accountFilter(r)
	if err != nil {
		return nil, err
	}
	raw := wantRaw(r)
	if !filtered {
		page, err := search.Tweets(ctx, c, q, product, count, r.URL.Query().Get("cursor"))
		if err != nil {
			return nil, err
		}
		return tweetPage(page, raw), nil
	}
	kept, next, dropped, err := collectFiltered(ctx, count, r.URL.Query().Get("cursor"),
		func(ctx context.Context, cursor string) ([]*tweets.Tweet, string, error) {
			page, err := search.Tweets(ctx, c, q, product, count, cursor)
			if err != nil {
				return nil, "", err
			}
			return append(page.Items, page.Buffered()...), page.NextCursor, nil
		},
		func(t *tweets.Tweet) bool { return f.Match(t.User) })
	if err != nil {
		return nil, err
	}
	out := pageJSON[tweetJSON]{Items: []tweetJSON{}, NextCursor: next, FilteredOut: &dropped}
	for _, t := range kept {
		out.Items = append(out.Items, *toTweet(t, raw))
	}
	return out, nil
}

func (s *server) searchUsers(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	q, count, err := searchParams(r)
	if err != nil {
		return nil, err
	}
	if c.IsGuest() {
		return nil, errNeedsLogin
	}
	f, filtered, err := accountFilter(r)
	if err != nil {
		return nil, err
	}
	fetch := func(ctx context.Context, cursor string) ([]*users.User, string, error) {
		page, err := search.Users(ctx, c, q, count, cursor)
		if err != nil {
			return nil, "", err
		}
		return append(page.Items, page.Buffered()...), page.NextCursor, nil
	}
	raw := wantRaw(r)
	out := pageJSON[userJSON]{Items: []userJSON{}}
	var list []*users.User
	if filtered {
		var dropped int
		if list, out.NextCursor, dropped, err = collectFiltered(ctx, count, r.URL.Query().Get("cursor"), fetch, f.Match); err != nil {
			return nil, err
		}
		out.FilteredOut = &dropped
	} else if list, out.NextCursor, err = fetch(ctx, r.URL.Query().Get("cursor")); err != nil {
		return nil, err
	}
	for _, u := range list {
		out.Items = append(out.Items, *toUser(u, raw))
	}
	return out, nil
}

// filterPageBudget is how many X pages one filtered request may read:
// each is another call on the account.
const filterPageBudget = 5

// collectFiltered reads X pages from cursor on, keeping the items keep
// accepts, until count are kept, the page budget is spent or the results
// end. next is the cursor past the last page read, "" when X returned an
// empty page (the end). A failure after the first page ends the request
// early with what was collected.
func collectFiltered[T any](ctx context.Context, count int, cursor string,
	fetch func(ctx context.Context, cursor string) ([]T, string, error), keep func(T) bool) (kept []T, next string, dropped int, err error) {
	next = cursor
	for pages := 0; pages < filterPageBudget; pages++ {
		items, cur, err := fetch(ctx, next)
		if err != nil {
			if pages == 0 {
				return nil, "", 0, err
			}
			break
		}
		if len(items) == 0 {
			return kept, "", dropped, nil
		}
		for _, it := range items {
			if keep(it) {
				kept = append(kept, it)
			} else {
				dropped++
			}
		}
		next = cur
		if len(kept) >= count || next == "" {
			break
		}
	}
	return kept, next, dropped, nil
}

// accountFilter reads the account filter parameters; filtered is false
// when none sets a condition.
func accountFilter(r *http.Request) (f users.Filter, filtered bool, err error) {
	q := r.URL.Query()
	intParam := func(name string, min int) (int, error) {
		v := q.Get(name)
		if v == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min {
			return 0, badRequest{fmt.Sprintf("%s must be a whole number of at least %d", name, min)}
		}
		return n, nil
	}
	boolParam := func(name string) (bool, error) {
		v := q.Get(name)
		if v == "" {
			return false, nil
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, badRequest{name + " must be true or false"}
		}
		return b, nil
	}
	if f.MinFollowers, err = intParam("min_followers", 0); err != nil {
		return
	}
	if f.MaxFollowers, err = intParam("max_followers", 1); err != nil {
		return
	}
	if f.MaxFollowers > 0 && f.MaxFollowers < f.MinFollowers {
		return f, false, badRequest{"max_followers must not be below min_followers"}
	}
	days, err := intParam("min_account_age_days", 0)
	if err != nil {
		return
	}
	f.MinAccountAge = time.Duration(days) * 24 * time.Hour
	if v := q.Get("min_follow_ratio"); v != "" {
		x, perr := strconv.ParseFloat(v, 64)
		if perr != nil || x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return f, false, badRequest{"min_follow_ratio must be a number of at least 0"}
		}
		f.MinFollowRatio = x
	}
	for name, dst := range map[string]*bool{
		"has_bio": &f.HasBio, "has_website": &f.HasWebsite, "has_email": &f.HasEmail,
		"exclude_default_avatar": &f.ExcludeDefaultAvatar, "exclude_automated": &f.ExcludeAutomated,
		"business_only": &f.BusinessOnly,
	} {
		if *dst, err = boolParam(name); err != nil {
			return
		}
	}
	return f, !f.IsZero(), nil
}

func searchParams(r *http.Request) (string, int, error) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return "", 0, badRequest{"q is required"}
	}
	count, err := countParam(r)
	return q, count, err
}

func countParam(r *http.Request) (int, error) {
	v := r.URL.Query().Get("count")
	if v == "" {
		return 20, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 100 {
		return 0, badRequest{"count must be a number from 1 to 100"}
	}
	return n, nil
}

func wantRaw(r *http.Request) bool {
	v, _ := strconv.ParseBool(r.URL.Query().Get("raw"))
	return v
}

// --- response shapes; openapi.yaml describes them ---

type userJSON struct {
	ID              string     `json:"id"`
	ScreenName      string     `json:"screen_name"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Location        string     `json:"location,omitempty"`
	URL             string     `json:"url,omitempty"`
	ProfileImageURL string     `json:"profile_image_url,omitempty"`
	CreatedAt       *time.Time `json:"created_at,omitempty"`
	FollowersCount  int        `json:"followers_count"`
	FollowingCount  int        `json:"following_count"`
	TweetsCount     int        `json:"tweets_count"`
	ListedCount     int        `json:"listed_count"`
	Verified        bool       `json:"verified"`
	IsBlueVerified  bool       `json:"is_blue_verified"`
	// Contact and account details for prospecting.
	Website             string         `json:"website,omitempty"`
	DescriptionURLs     []string       `json:"description_urls"`
	Emails              []string       `json:"emails"`
	VerifiedType        string         `json:"verified_type,omitempty"`
	BusinessAccount     map[string]any `json:"business_account,omitempty"`
	IsBusiness          bool           `json:"is_business"`
	DefaultProfileImage bool           `json:"default_profile_image"`
	IsAutomated         bool           `json:"is_automated"`
	Protected           bool           `json:"protected"`
	Raw                 map[string]any `json:"raw,omitempty"`
}

type mediaJSON struct {
	Type     string `json:"type"`
	URL      string `json:"url"`
	VideoURL string `json:"video_url,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

type tweetJSON struct {
	ID            string         `json:"id"`
	URL           string         `json:"url"`
	Text          string         `json:"text"`
	Lang          string         `json:"lang,omitempty"`
	CreatedAt     *time.Time     `json:"created_at,omitempty"`
	Author        *userJSON      `json:"author,omitempty"`
	ReplyCount    int            `json:"reply_count"`
	RetweetCount  int            `json:"retweet_count"`
	LikeCount     int            `json:"like_count"`
	QuoteCount    int            `json:"quote_count"`
	BookmarkCount int            `json:"bookmark_count"`
	ViewCount     *int           `json:"view_count,omitempty"`
	InReplyToID   string         `json:"in_reply_to_id,omitempty"`
	Hashtags      []string       `json:"hashtags,omitempty"`
	Media         []mediaJSON    `json:"media,omitempty"`
	Quoted        *tweetJSON     `json:"quoted,omitempty"`
	Retweeted     *tweetJSON     `json:"retweeted,omitempty"`
	Raw           map[string]any `json:"raw,omitempty"`
}

type pageJSON[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	// FilteredOut is set when account filters were applied: how many
	// results they dropped.
	FilteredOut *int `json:"filtered_out,omitempty"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

func toUser(u *users.User, raw bool) *userJSON {
	if u == nil {
		return nil
	}
	out := &userJSON{
		ID: u.ID, ScreenName: u.ScreenName, Name: u.Name, Description: u.Description,
		Location: u.Location, URL: u.URL, ProfileImageURL: u.ProfileImageURL,
		CreatedAt:      timePtr(u.CreatedAtTime()),
		FollowersCount: u.FollowersCount, FollowingCount: u.FollowingCount,
		TweetsCount: u.StatusesCount, ListedCount: u.ListedCount,
		Verified: u.Verified, IsBlueVerified: u.IsBlueVerified,
		Website: u.Website(), DescriptionURLs: u.ExpandedDescriptionURLs(), Emails: u.Emails(),
		VerifiedType: u.VerifiedType, BusinessAccount: u.BusinessAccount(), IsBusiness: u.IsBusiness(),
		DefaultProfileImage: u.HasDefaultAvatar(), IsAutomated: u.IsAutomated, Protected: u.Protected,
	}
	if raw {
		out.Raw = u.Raw
	}
	return out
}

func toTweet(t *tweets.Tweet, raw bool) *tweetJSON {
	if t == nil {
		return nil
	}
	out := &tweetJSON{
		ID: t.ID, URL: t.URL(), Text: t.FullText, Lang: t.Lang,
		CreatedAt: timePtr(t.CreatedAtTime()), Author: toUser(t.User, false),
		ReplyCount: t.ReplyCount, RetweetCount: t.RetweetCount, LikeCount: t.FavoriteCount,
		QuoteCount: t.QuoteCount, BookmarkCount: t.BookmarkCount, ViewCount: t.ViewCount,
		InReplyToID: t.InReplyTo, Hashtags: t.Hashtags,
		Quoted: toTweet(t.Quote, false), Retweeted: toTweet(t.RetweetedTweet, false),
	}
	for _, m := range t.Media {
		mj := mediaJSON{Type: m.Type, URL: m.SourceURL(), Width: m.Width, Height: m.Height}
		if s := m.BestStream(); s != nil {
			mj.VideoURL = s.URL
		}
		out.Media = append(out.Media, mj)
	}
	if raw {
		out.Raw = t.Raw
	}
	return out
}

// tweetPage passes on every item X sent for the page, buffered ones
// included: the cursor handed back points past all of them.
func tweetPage(page *twitg0.Result[*tweets.Tweet], raw bool) pageJSON[tweetJSON] {
	out := pageJSON[tweetJSON]{Items: []tweetJSON{}, NextCursor: page.NextCursor}
	for _, t := range append(page.Items, page.Buffered()...) {
		out.Items = append(out.Items, *toTweet(t, raw))
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string, retryAfter int) {
	type body struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		RetryAfter int    `json:"retry_after,omitempty"`
	}
	writeJSON(w, status, map[string]body{"error": {code, msg, retryAfter}})
}

func (s *server) docs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>twitg0 API</title>
<link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@%[1]s/swagger-ui.css">
</head>
<body>
<div id="swagger-ui"></div>
<script src="https://unpkg.com/swagger-ui-dist@%[1]s/swagger-ui-bundle.js" crossorigin></script>
<script>window.ui = SwaggerUIBundle({url: "/openapi.yaml", dom_id: "#swagger-ui"});</script>
</body>
</html>
`, swaggerUIVersion)
}

// --- Spaces ---

func (s *server) getSpace(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	space, err := getSpace(ctx, spaces.New(c), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return toSpace(space, wantRaw(r)), nil
}

func (s *server) getSpaceStream(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	sp := spaces.New(c)
	space, err := getSpace(ctx, sp, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	u, err := sp.StreamURL(ctx, space)
	if err != nil {
		return nil, err
	}
	if u == "" {
		return nil, fmt.Errorf("%w: space %s has no stream (state %s)", twitg0.ErrNotFound, space.ID, space.State)
	}
	return map[string]string{"hls_url": u}, nil
}

func (s *server) searchSpaces(ctx context.Context, c *twitg0.Client, r *http.Request) (any, error) {
	q, count, err := searchParams(r)
	if err != nil {
		return nil, err
	}
	filter := spaces.SpaceSearchLive
	switch f := r.URL.Query().Get("filter"); f {
	case "", "live":
	case "upcoming":
		filter = spaces.SpaceSearchUpcoming
	case "top":
		filter = spaces.SpaceSearchTop
	default:
		return nil, badRequest{"filter must be live, upcoming or top"}
	}
	if c.IsGuest() {
		return nil, errNeedsLogin
	}
	found, err := spaces.New(c).Search(ctx, q, &spaces.SearchOptions{Filter: filter})
	if err != nil {
		return nil, err
	}
	if len(found) > count {
		found = found[:count]
	}
	raw := wantRaw(r)
	out := pageJSON[spaceJSON]{Items: []spaceJSON{}}
	for _, sp := range found {
		out.Items = append(out.Items, *toSpace(sp, raw))
	}
	return out, nil
}
