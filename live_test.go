package twitg0

import (
	"context"
	"os"
	"testing"
	"time"
)

// Live tests hit x.com and only run with TWITG0_LIVE=1.
func TestLiveGuestHandshake(t *testing.T) {
	if os.Getenv("TWITG0_LIVE") == "" {
		t.Skip("set TWITG0_LIVE=1 to run against x.com")
	}
	s, err := newSession(guestUserAgent, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := s.ensureTransaction(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := s.tx.Generate("GET", "/i/api/graphql/x/UserByScreenName")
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
	g, err := NewGuest()
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Activate(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := g.GetUserByScreenName(ctx, "golang")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("user: id=%s name=%q followers=%d created=%s", u.ID, u.Name, u.FollowersCount, u.CreatedAt)
	if u.ScreenName == "" || u.ID == "" {
		t.Fatalf("empty user: %+v", u)
	}
	u2, err := g.GetUserByID(ctx, u.ID)
	if err != nil || u2.ScreenName != u.ScreenName {
		t.Fatalf("by id: %v %+v", err, u2)
	}
	tw, err := g.GetTweetByID(ctx, "20")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tweet: %s by @%s: %q favs=%d", tw.ID, tw.User.ScreenName, tw.FullText, tw.FavoriteCount)
}
