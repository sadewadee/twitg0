// Impersonate compares Go's own TLS fingerprint with Chrome's against x.com:
// it runs the same guest calls through both transports and prints which
// ones X lets through. Run it from the machine and network you will deploy
// on - the answer depends on both.
//
//	go run ./examples/impersonate
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/impersonate"
	"github.com/sadewadee/twitg0/timelines"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

func main() {
	chrome, err := impersonate.Chrome()
	if err != nil {
		log.Fatal(err)
	}
	probe("go default", nil)
	probe("chrome", chrome)
}

func probe(name string, transport twitg0.Doer) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var opts []twitg0.Option
	if transport != nil {
		opts = append(opts, twitg0.WithHTTPClient(transport))
	}
	guest, err := twitg0.NewGuest(opts...)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s\n", name)
	report("  activate guest token ", guest.Activate(ctx))
	user, err := users.GetByScreenName(ctx, guest, "golang")
	report("  UserByScreenName     ", err)
	if user != nil {
		_, err = users.GetByID(ctx, guest, user.ID)
		report("  UserByRestId         ", err)
		_, err = timelines.GetUserTweets(ctx, guest, user.ID, timelines.TweetTypeTweets, 5, "")
		report("  UserTweets           ", err)
	}
	_, err = tweets.GetByID(ctx, guest, "20", "")
	report("  TweetResultByRestId  ", err)
}

func report(what string, err error) {
	switch {
	case err == nil:
		fmt.Println(what, "ok")
	case errors.Is(err, twitg0.ErrForbidden):
		fmt.Println(what, "403 (blocked)")
	default:
		fmt.Printf("%s %.70v\n", what, err)
	}
}
