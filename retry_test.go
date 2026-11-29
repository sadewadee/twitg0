package twitg0_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

var fastRetry = twitg0.WithRetry(twitg0.Retry{Attempts: 2, Backoff: time.Millisecond})

func TestRetryReadAfterServerError(t *testing.T) {
	c, fx := fakex.NewClient(t, fastRetry)
	var calls atomic.Int32
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) {
		if calls.Add(1) == 1 {
			return 503, `{"errors":[{"message":"Over capacity","code":130}]}`
		}
		return 200, fakex.UserJSON
	})
	u, err := users.GetByScreenName(context.Background(), c, "gopher")
	if err != nil || u.ID != "42" || calls.Load() != 2 {
		t.Fatalf("user %+v, %v after %d calls", u, err, calls.Load())
	}

	// Attempts bound the repeats.
	fx.OnStatus("UserByScreenName", 502, `bad gateway`)
	before := fx.Count("UserByScreenName")
	if _, err := users.GetByScreenName(context.Background(), c, "gopher"); !errors.Is(err, twitg0.ErrServer) {
		t.Fatalf("want ErrServer, got %v", err)
	}
	if n := fx.Count("UserByScreenName") - before; n != 3 {
		t.Errorf("1 call + 2 repeats expected, got %d", n)
	}
}

func TestRetryNeverRepeatsAWrite(t *testing.T) {
	c, fx := fakex.NewClient(t, fastRetry)
	fx.OnStatus("POST https://x.com/i/api/graphql/", 503, `{}`)
	if err := tweets.Favorite(context.Background(), c, "5"); !errors.Is(err, twitg0.ErrServer) {
		t.Fatalf("want ErrServer, got %v", err)
	}
	if n := fx.Count("/FavoriteTweet"); n != 1 {
		t.Errorf("a write must not be repeated after a server error: %d calls", n)
	}
}

func TestRetryOff(t *testing.T) {
	c, fx := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{}))
	fx.OnStatus("UserByScreenName", 503, `{}`)
	users.GetByScreenName(context.Background(), c, "gopher")
	if n := fx.Count("UserByScreenName"); n != 1 {
		t.Errorf("Retry{} must not repeat: %d calls", n)
	}
}

func TestRetryDroppedConnection(t *testing.T) {
	fx := fakex.New(t)
	flaky := &dropFirst{X: fx, match: "UserByScreenName"}
	c, err := twitg0.New(twitg0.WithHTTPClient(flaky), fastRetry)
	if err != nil {
		t.Fatal(err)
	}
	c.SetCookies(map[string]string{"auth_token": "tok", "ct0": "csrf"})
	fx.On("UserByScreenName", fakex.UserJSON)
	if _, err := users.GetByScreenName(context.Background(), c, "gopher"); err != nil || flaky.seen.Load() != 2 {
		t.Fatalf("%v after %d attempts", err, flaky.seen.Load())
	}
}

// dropFirst fails the first request matching match as a reset connection
// would.
type dropFirst struct {
	*fakex.X
	match string
	seen  atomic.Int32
}

func (d *dropFirst) Do(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.String(), d.match) && d.seen.Add(1) == 1 {
		return nil, errors.New("connection reset by peer")
	}
	return d.X.Do(req)
}

func TestRetryWaitsForRateLimit(t *testing.T) {
	c, fx := fakex.NewClient(t, twitg0.WithRetry(twitg0.Retry{Attempts: 1, MaxRateLimitWait: 5 * time.Second}))
	fx.On("user_state.json", `{"userState":"normal"}`)
	var calls atomic.Int32
	reset := strconv.FormatInt(time.Now().Unix()+1, 10)
	fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) {
		calls.Add(1)
		return 200, fakex.UserJSON
	})
	fx.OnResponse("UserByScreenName", 429, http.Header{"X-Rate-Limit-Reset": {reset}}, `{"errors":[{"code":88,"message":"Rate limit exceeded"}]}`)
	go func() {
		// Lift the limit once the client is waiting.
		time.Sleep(200 * time.Millisecond)
		fx.OnFunc("UserByScreenName", func(fakex.Call) (int, string) { return 200, fakex.UserJSON })
	}()
	start := time.Now()
	if _, err := users.GetByScreenName(context.Background(), c, "gopher"); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond {
		t.Errorf("the call did not wait for the reset: %v", waited)
	}
}

func TestRateLimitNotWaitedByDefault(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("user_state.json", `{"userState":"normal"}`)
	reset := strconv.FormatInt(time.Now().Unix()+1, 10)
	fx.OnResponse("UserByScreenName", 429, http.Header{"X-Rate-Limit-Reset": {reset}}, `{"errors":[{"code":88}]}`)
	_, err := users.GetByScreenName(context.Background(), c, "gopher")
	var apiErr *twitg0.APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, twitg0.ErrTooManyRequests) || apiErr.RateLimitReset() == 0 {
		t.Fatalf("want ErrTooManyRequests with a reset time, got %v", err)
	}
	if n := fx.Count("UserByScreenName"); n != 1 {
		t.Errorf("a 429 must come back at once by default: %d calls", n)
	}
}

func TestRetryRenewsGuestToken(t *testing.T) {
	c, fx := fakex.NewGuestClient(t)
	fx.On("guest/activate.json", `{"guest_token":"g1"}`)
	if err := c.Activate(context.Background()); err != nil {
		t.Fatal(err)
	}
	fx.On("guest/activate.json", `{"guest_token":"g2"}`)
	var calls atomic.Int32
	fx.OnFunc("UserByScreenName", func(call fakex.Call) (int, string) {
		calls.Add(1)
		if call.Header.Get("X-Guest-Token") == "g1" {
			return 403, `{"errors":[{"code":239,"message":"Bad guest token."}]}`
		}
		return 200, fakex.UserJSON
	})
	if _, err := users.GetByScreenName(context.Background(), c, "gopher"); err != nil || c.GuestToken() != "g2" || calls.Load() != 2 {
		t.Fatalf("%v, token %q, %d calls", err, c.GuestToken(), calls.Load())
	}
}

func TestDelay(t *testing.T) {
	c, fx := fakex.NewClient(t, twitg0.WithDelay(40*time.Millisecond, 60*time.Millisecond))
	fx.On("UserByScreenName", fakex.UserJSON)
	start := time.Now()
	for range 2 {
		if _, err := users.GetByScreenName(context.Background(), c, "gopher"); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 80*time.Millisecond {
		t.Errorf("two calls with a 40-60ms delay took %v", took)
	}
	if _, err := twitg0.New(twitg0.WithDelay(-time.Second, 0)); err == nil {
		t.Error("a negative delay must be refused")
	}
	if _, err := twitg0.New(twitg0.WithRetry(twitg0.Retry{Attempts: -1})); err == nil {
		t.Error("negative attempts must be refused")
	}
}

func TestDelayStopsWithContext(t *testing.T) {
	c, fx := fakex.NewClient(t, twitg0.WithDelay(time.Hour, time.Hour))
	fx.On("UserByScreenName", fakex.UserJSON)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := users.GetByScreenName(ctx, c, "gopher"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want the context's error, got %v", err)
	}
}
