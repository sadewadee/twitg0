package tweets

import (
	"context"
	"errors"
	"testing"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/fakex"
)

func TestGetByIDAsGuest(t *testing.T) {
	c, fx := fakex.NewGuestClient(t)
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{"result":`+fakex.TweetReadResultJSON("20", "12")+`}}}`)
	tw, err := GetByID(context.Background(), c, "20", "")
	if err != nil || tw.ID != "20" || tw.User == nil || tw.User.ID != "12" {
		t.Fatalf("tweet = %+v, %v", tw, err)
	}
	if fx.Count("/TweetDetail?") != 0 {
		t.Error("a guest must not ask for TweetDetail")
	}
	fx.On("/TweetResultByRestId?", `{"data":{"tweetResult":{}}}`)
	if _, err := GetByID(context.Background(), c, "21", ""); !errors.Is(err, twitg0.ErrTweetUnavailable) {
		t.Errorf("want ErrTweetUnavailable, got %v", err)
	}
}
