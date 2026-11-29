package twitg0_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/bookmarks"
	"github.com/sadewadee/twitg0/dm"
	"github.com/sadewadee/twitg0/lists"
	"github.com/sadewadee/twitg0/notifications"
	"github.com/sadewadee/twitg0/search"
	"github.com/sadewadee/twitg0/timelines"
	"github.com/sadewadee/twitg0/trends"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// TestLiveAccount exercises the read-only calls of a logged-in session
// against x.com. It only runs when TWITG0_COOKIES names a cookie export;
// it never posts, likes, follows or sends anything.
//
//	TWITG0_COOKIES=cookies.json go test -run TestLiveAccount -v .
func TestLiveAccount(t *testing.T) {
	path := os.Getenv("TWITG0_COOKIES")
	if path == "" {
		t.Skip("set TWITG0_COOKIES to a cookie export to run against x.com")
	}
	c, err := twitg0.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.LoadCookies(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// One call at a time, with a pause between them: this is a real account.
	step := func(name string, f func(t *testing.T)) {
		t.Run(name, f)
		time.Sleep(1500 * time.Millisecond)
	}
	logPage := func(t *testing.T, what string, n int, next string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		t.Logf("%s: %d items, next cursor %v", what, n, next != "")
	}

	var me *users.User
	step("session", func(t *testing.T) {
		ok, err := c.IsLoggedIn(ctx)
		if err != nil || !ok {
			t.Fatalf("IsLoggedIn = %v, %v", ok, err)
		}
		if me, err = users.Me(ctx, c); err != nil {
			t.Fatal(err)
		}
		if me.ID == "" || me.ScreenName == "" {
			t.Fatalf("empty account: %+v", me)
		}
		t.Logf("logged in; account has %d followers, %d following", me.FollowersCount, me.FollowingCount)
	})
	if me == nil {
		t.FailNow()
	}

	step("home timeline", func(t *testing.T) {
		page, err := timelines.GetHome(ctx, c, 20, nil, "")
		logPage(t, "GetHome", lenOr(page), cursorOf(page), err)
		checkTweets(t, page)
	})
	step("latest timeline", func(t *testing.T) {
		page, err := timelines.GetLatest(ctx, c, 20, nil, "")
		logPage(t, "GetLatest", lenOr(page), cursorOf(page), err)
		checkTweets(t, page)
	})
	step("tweet detail with replies", func(t *testing.T) {
		tw, err := tweets.GetByID(ctx, c, "20", "")
		if err != nil {
			t.Fatal(err)
		}
		if tw.ID != "20" || tw.User == nil || tw.FullText == "" {
			t.Fatalf("bad tweet: %+v", tw)
		}
		t.Logf("tweet 20 by @%s, %d likes", tw.User.ScreenName, tw.FavoriteCount)
	})
	step("search tweets", func(t *testing.T) {
		page, err := search.Tweets(ctx, c, "golang", search.Latest, 20, "")
		logPage(t, "search.Tweets", lenOr(page), cursorOf(page), err)
		if page.Len() == 0 {
			t.Error("a search for golang came back empty")
		}
		checkTweets(t, page)
		if next, err := page.Next(ctx); err != nil {
			t.Errorf("second page: %v", err)
		} else {
			t.Logf("second page: %d items", next.Len())
		}
	})
	step("search users", func(t *testing.T) {
		page, err := search.Users(ctx, c, "golang", 10, "")
		logPage(t, "search.Users", lenOr(page), cursorOf(page), err)
		if page.Len() == 0 {
			t.Error("no accounts found for golang")
		}
	})
	step("followers", func(t *testing.T) {
		page, err := users.GetFollowing(ctx, c, me.ID, 20, "")
		logPage(t, "GetFollowing", lenOr(page), cursorOf(page), err)
	})
	step("notifications", func(t *testing.T) {
		page, err := notifications.Get(ctx, c, notifications.NotificationsAll, 20, "")
		logPage(t, "notifications.Get", lenOr(page), cursorOf(page), err)
	})
	step("bookmarks", func(t *testing.T) {
		page, err := bookmarks.Get(ctx, c, 20, "", "")
		logPage(t, "bookmarks.Get", lenOr(page), cursorOf(page), err)
	})
	step("lists", func(t *testing.T) {
		page, err := lists.GetAll(ctx, c, 20, "")
		logPage(t, "lists.GetAll", lenOr(page), cursorOf(page), err)
	})
	step("dm inbox", func(t *testing.T) {
		page, err := dm.GetInbox(ctx, c, "")
		logPage(t, "dm.GetInbox", lenOr(page), cursorOf(page), err)
	})
	step("trends", func(t *testing.T) {
		got, err := trends.Get(ctx, c, trends.TrendsTrending, 20, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Error("no trends")
		}
		t.Logf("trends: %d", len(got))
	})
	step("rate limit headers", func(t *testing.T) {
		if n, ok := c.RateLimitRemaining(); ok {
			t.Logf("rate limit remaining on the last call: %d", n)
		}
	})
}

func lenOr[T any](r *twitg0.Result[T]) int {
	if r == nil {
		return 0
	}
	return r.Len()
}

func cursorOf[T any](r *twitg0.Result[T]) string {
	if r == nil {
		return ""
	}
	return r.NextCursor
}

// checkTweets flags tweets the parser could not fill in.
func checkTweets(t *testing.T, page *twitg0.Result[*tweets.Tweet]) {
	t.Helper()
	if page == nil {
		return
	}
	for _, tw := range page.Items {
		switch {
		case tw.ID == "":
			t.Errorf("tweet without id: %+v", tw)
		case tw.User == nil || tw.User.ScreenName == "":
			t.Errorf("tweet %s without author", tw.ID)
		case tw.FullText == "" && len(tw.Media) == 0:
			t.Errorf("tweet %s without text or media", tw.ID)
		case tw.CreatedAtTime().IsZero():
			t.Errorf("tweet %s without a parsable created_at %q", tw.ID, tw.CreatedAt)
		}
	}
}

