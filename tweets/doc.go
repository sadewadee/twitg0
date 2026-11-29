// Package tweets reads and writes tweets: lookup with replies and threads,
// posting (replies, polls, media, long posts), deleting, likes, retweets,
// pins and scheduled tweets.
//
//	tw, err := tweets.GetByID(ctx, client, "20", "")
//	posted, err := tweets.Create(ctx, client, "hello", nil)
package tweets
