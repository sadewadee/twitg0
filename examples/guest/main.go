// Guest reads a public profile and tweet without an account.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/sadewadee/twitg0"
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
	user, err := guest.GetUserByScreenName(ctx, "golang")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s (@%s): %d followers\n", user.Name, user.ScreenName, user.FollowersCount)

	tweet, err := guest.GetTweetByID(ctx, "20")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("@%s: %s\n", tweet.User.ScreenName, tweet.FullText)
}
