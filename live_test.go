package twitg0_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/timelines"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// Live tests hit x.com and only run with TWITG0_LIVE=1.
func TestLiveGuestHandshake(t *testing.T) {
	if os.Getenv("TWITG0_LIVE") == "" {
		t.Skip("set TWITG0_LIVE=1 to run against x.com")
	}
	c, err := twitg0.NewGuest()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s := core.From(c)
	if err := s.EnsureTransaction(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := s.TransactionID(http.MethodGet, "/i/api/graphql/x/UserByScreenName")
	if err != nil || len(id) < 80 {
		t.Fatalf("id=%q err=%v", id, err)
	}
	t.Logf("transaction id: %s", id)
}

func TestLiveGuest(t *testing.T) {
	if os.Getenv("TWITG0_LIVE") == "" {
		t.Skip("set TWITG0_LIVE=1 to run against x.com")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	g, err := twitg0.NewGuest()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Activate(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := users.GetByScreenName(ctx, g, "golang")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("user: id=%s name=%q followers=%d created=%s", u.ID, u.Name, u.FollowersCount, u.CreatedAt)
	if u.ScreenName == "" || u.ID == "" {
		t.Fatalf("empty user: %+v", u)
	}
	// Cloudflare blocks this one path from some networks; that says
	// nothing about the client, so it is logged rather than failed.
	switch u2, err := users.GetByID(ctx, g, u.ID); {
	case errors.Is(err, twitg0.ErrForbidden):
		t.Logf("UserByRestId is blocked from this network: %.60v", err)
	case err != nil || u2.ScreenName != u.ScreenName:
		t.Fatalf("by id: %v %+v", err, u2)
	}
	page, err := timelines.GetUserTweets(ctx, g, u.ID, timelines.TweetTypeTweets, 5, "")
	if err != nil || page.Len() == 0 {
		t.Fatalf("user tweets: %v", err)
	}
	tw, err := tweets.GetByID(ctx, g, "20", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tweet: %s by @%s: %q favs=%d", tw.ID, tw.User.ScreenName, tw.FullText, tw.FavoriteCount)
}
