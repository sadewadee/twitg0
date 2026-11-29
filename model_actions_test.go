package twitg0

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUserShortcuts(t *testing.T) {
	c, fx := newTestClient(t)
	ctx := context.Background()
	fx.on("/Followers?", relationsTimelineJSON)
	fx.on("/i/api/1.1/", `{"id":7,"id_str":"7","screen_name":"bob","name":"Bob"}`)
	u := &User{ID: "42", client: c}

	// A zero count sends twifork's default of 20.
	if _, err := u.GetFollowers(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if v := fx.last("/Followers?").Query["variables"]; !strings.Contains(v, `"count":20`) || !strings.Contains(v, `"userId":"42"`) {
		t.Errorf("variables = %s", v)
	}

	// The relation shortcuts hand back what the Client method does.
	got, err := u.Follow(ctx)
	if err != nil || got == nil || got.ID != "7" {
		t.Fatalf("follow: %+v %v", got, err)
	}
	if !strings.Contains(fx.last("friendships/create.json").Body, "user_id=42") {
		t.Errorf("follow body = %q", fx.last("friendships/create.json").Body)
	}

	var detached *User
	if _, err = detached.Follow(ctx); !errors.Is(err, errDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
	if _, err = (&User{ID: "1"}).GetFollowers(ctx, 5); !errors.Is(err, errDetached) {
		t.Errorf("want errDetached, got %v", err)
	}
}
