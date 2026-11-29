// Guest reads a public profile and tweet without an account.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

func main() {
	ctx := context.Background()
	guest, err := twitg0.NewGuest()
	if err != nil {
		log.Fatal(err)
	}
	if err := guest.Activate(ctx); err != nil {
		log.Fatal(err)
	}
	user, err := users.GetByScreenName(ctx, guest, "golang")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s (@%s): %d followers\n", user.Name, user.ScreenName, user.FollowersCount)

	tweet, err := tweets.GetByID(ctx, guest, "20", "")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("@%s: %s\n", tweet.User.ScreenName, tweet.FullText)
}
