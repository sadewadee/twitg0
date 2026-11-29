package users

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

func TestUserShortcuts(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/Followers?", relationsTimelineJSON)
	fx.On("/i/api/1.1/", `{"id":7,"id_str":"7","screen_name":"bob","name":"Bob"}`)
	u := ParseV11(c, map[string]any{"id_str": "42"})

	// A zero count sends twifork's default of 20.
	if _, err := u.GetFollowers(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/Followers?").Query["variables"]; !strings.Contains(v, `"count":20`) || !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("variables = %s", v)
	}

	// The relation shortcuts hand back what the package function does.
	got, err := u.Follow(ctx)
	if err != nil || got == nil || got.ID != "7" {
		t.Fatalf("follow: %+v %v", got, err)
	}
	if !strings.Contains(fx.Last("friendships/create.json").Body, "user_id=42") {
		t.Errorf("follow body = %q", fx.Last("friendships/create.json").Body)
	}

	var detached *User
	if _, err = detached.Follow(ctx); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want ErrDetached, got %v", err)
	}
	if _, err = (&User{ID: "1"}).GetFollowers(ctx, 5); !errors.Is(err, twitg0.ErrDetached) {
		t.Errorf("want ErrDetached, got %v", err)
	}
}
