package twitg0

import "github.com/sadewadee/twitg0/internal/core"

// Result is one page of items plus the means to fetch the pages around it.
//
// Paginate with Next, not by feeding NextCursor back into the call. X
// ignores count on most endpoints and hands back far more than was asked
// for; the surplus is buffered here and served by Next before another
// request goes out. NextCursor already points past that surplus, so making
// the call again with it skips every buffered item.
//
// Stop on an empty page, not on an empty cursor: X hands a cursor back on an
// empty page too.
//
//	page, err := search.Tweets(ctx, client, "golang", search.Latest, 20, "")
//	for err == nil && len(page.Items) > 0 {
//	    ...
//	    page, err = page.Next(ctx)
//	}
type Result[T any] = core.Result[T]
