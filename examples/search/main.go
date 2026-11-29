// Search prints the latest tweets for a query, three pages deep.
//
//	go run ./examples/search cookies.json "golang"
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/search"
)

func main() {
	if len(os.Args) < 3 {
		log.Fatal("usage: search <cookies.json> <query>")
	}
	ctx := context.Background()
	client, err := twitg0.New()
	if err != nil {
		log.Fatal(err)
	}
	if err := client.LoadCookies(os.Args[1]); err != nil {
		log.Fatal(err)
	}
	if ok, err := client.IsLoggedIn(ctx); err != nil || !ok {
		log.Fatalf("cookies are stale - export them again (err: %v)", err)
	}

	page, err := search.Tweets(ctx, client, os.Args[2], search.Latest, 20, "")
	for n := 0; err == nil && page.Len() > 0 && n < 3; n++ {
		for _, t := range page.Items {
			fmt.Printf("%s @%s: %s\n", t.CreatedAt, t.User.ScreenName, t.FullText)
		}
		page, err = page.Next(ctx)
	}
	if err != nil {
		log.Fatal(err)
	}
}
