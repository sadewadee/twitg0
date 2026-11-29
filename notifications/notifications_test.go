package notifications

import (
	"context"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

const notificationsAllJSON = `{"globalObjects":{
 "users":{
  "100":{"id":100,"id_str":"100","name":"Alice","screen_name":"alice"},
  "200":{"id":200,"id_str":"200","name":"Me","screen_name":"me"}},
 "tweets":{
  "1900000000000000001":{"id_str":"1900000000000000001","user_id_str":"200","full_text":"my tweet","favorite_count":4,
    "entities":{"hashtags":[{"text":"go"}]}}},
 "notifications":{
  "OLD":{"id":"OLD","timestampMs":"1700000000000","icon":{"id":"person_icon"},
    "message":{"text":"Alice followed you","entities":[]},
    "template":{"aggregateUserActionsV1":{"targetObjects":[],"fromUsers":[{"user":{"id":"100"}}]}}},
  "NEW":{"id":"NEW","timestampMs":"1700000009999","icon":{"id":"heart_icon"},
    "message":{"text":"Alice liked your post"},
    "template":{"aggregateUserActionsV1":{"targetObjects":[{"tweet":{"id":"1900000000000000001"}}],"fromUsers":[{"user":{"id":"100"}},{"user":{"id":"200"}}]}}},
  "ODD":{"id":"ODD","timestampMs":"1700000005000","icon":{"id":"bird_icon"},
    "message":{"text":"There was a login to your account"},
    "template":{"genericV1":{}}}}},
 "timeline":{"id":"AAAA","instructions":[
  {"clearCache":{}},
  {"addEntries":{"entries":[
   {"entryId":"cursor-top-1","sortIndex":"9","content":{"operation":{"cursor":{"value":"TOPCUR","cursorType":"Top"}}}},
   {"entryId":"notification-NEW","sortIndex":"8","content":{"item":{"content":{"notification":{"id":"NEW"}}}}},
   {"entryId":"notification-OLD","sortIndex":"7","content":{"item":{"content":{"notification":{"id":"OLD"}}}}},
   {"entryId":"cursor-bottom-1","sortIndex":"0","content":{"operation":{"cursor":{"value":"BOTTOMCUR","cursorType":"Bottom"}}}}
  ]}}]}}`

func TestGetNotifications(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("notifications/all.json", notificationsAllJSON)

	page, err := Get(ctx, c, NotificationsAll, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 2 || page.NextCursor != "BOTTOMCUR" {
		t.Fatalf("bad page: %+v", page)
	}
	if q := fx.Last("notifications/all.json").Query; q["count"] != "2" || q["cursor"] != "" {
		t.Errorf("query = %v", q)
	}

	// In the order of the timeline entries, whatever order the object came in;
	// the one no entry names (ODD) follows.
	n := page.Items[0]
	if n.ID != "NEW" || n.TimestampMs != 1700000009999 || n.Message != "Alice liked your post" || jsonx.Str(n.Icon, "id") != "heart_icon" ||
		n.Time().UnixMilli() != 1700000009999 || n.String() != `<Notification id="NEW">` {
		t.Errorf("bad notification: %+v", n)
	}
	if n.FromUser == nil || n.FromUser.ScreenName != "alice" {
		t.Errorf("bad from user: %+v", n.FromUser)
	}
	if n.Tweet == nil || n.Tweet.ID != "1900000000000000001" || n.Tweet.Text != "my tweet" || n.Tweet.FavoriteCount != 4 ||
		len(n.Tweet.Hashtags) != 1 || n.Tweet.User == nil || n.Tweet.User.ScreenName != "me" {
		t.Errorf("bad tweet: %+v", n.Tweet)
	}
	if old := page.Items[1]; old.ID != "OLD" || old.Tweet != nil || old.FromUser == nil || old.FromUser.ID != "100" {
		t.Errorf("bad notification: %+v", old)
	}

	// The surplus comes out of the buffer, the page after it off the cursor.
	rest, err := page.Next(ctx)
	// A notification of another template has neither tweet nor user.
	if err != nil || rest.Len() != 1 || rest.Items[0].ID != "ODD" || rest.Items[0].Tweet != nil ||
		rest.Items[0].FromUser != nil || fx.Count("notifications/all.json") != 1 {
		t.Fatalf("bad buffered page: %+v, %v", rest, err)
	}
	if _, err = rest.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("notifications/all.json").Query; q["cursor"] != "BOTTOMCUR" || q["count"] != "2" {
		t.Errorf("next query = %v", q)
	}
}

func TestGetNotificationsMentions(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	// No `notifications` key: the mentions are the tweet-* entries. Tweet
	// 1900000000000000002 is context only and must not be reported.
	fx.On("notifications/mentions.json", `{"globalObjects":{
	 "users":{"100":{"id_str":"100","screen_name":"alice"}},
	 "tweets":{
	  "1900000000000000001":{"id_str":"1900000000000000001","user_id_str":"100","full_text":"@me hello"},
	  "1900000000000000002":{"id_str":"1900000000000000002","user_id_str":"100","full_text":"context"}}},
	 "timeline":{"instructions":[{"addEntries":{"entries":[
	  {"entryId":"tweet-1900000000000000001","content":{"item":{"content":{"tweet":{"id":"1900000000000000001"}}}}},
	  {"entryId":"tweet-1900000000000000001","content":{}},
	  {"entryId":"tweet-404","content":{}},
	  {"entryId":"cursor-bottom-5","content":{"operation":{"cursor":{"value":"MB"}}}}]}}]}}`)

	page, err := Get(ctx, c, "mentions", 40, "CUR")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.NextCursor != "MB" {
		t.Fatalf("bad page: %+v", page)
	}
	n := page.Items[0]
	// (1900000000000000001 >> 22) + 1288834974657
	if n.ID != "1900000000000000001" || n.TimestampMs != 1741830274949 || n.Message != "" || n.Icon == nil ||
		n.Tweet == nil || n.Tweet.Text != "@me hello" || n.FromUser == nil || n.FromUser.ScreenName != "alice" {
		t.Errorf("bad mention: %+v", n)
	}
	if q := fx.Last("notifications/mentions.json").Query; q["cursor"] != "CUR" || q["count"] != "40" {
		t.Errorf("query = %v", q)
	}

	// Other tabs do not fall back to tweets, and survive an empty body.
	fx.On("notifications/verified.json", `{"globalObjects":{"tweets":{}},"timeline":{"instructions":[]}}`)
	if page, err = Get(ctx, c, NotificationsVerified, 40, ""); err != nil || page.Len() != 0 || page.NextCursor != "" {
		t.Fatalf("%+v, %v", page, err)
	}
	if _, err = Get(ctx, c, "Everything", 40, ""); err == nil {
		t.Error("want an error for an unknown type")
	}
}

// Without entries naming them, notifications keep the order of the object.
func TestNotificationSortFallback(t *testing.T) {
	ns := []*Notification{{ID: "a", TimestampMs: 1}, {ID: "b", TimestampMs: 3}, {ID: "c", TimestampMs: 2}}
	notificationSort(ns, nil)
	if ns[0].ID != "a" || ns[1].ID != "b" || ns[2].ID != "c" {
		t.Errorf("order = %s %s %s", ns[0].ID, ns[1].ID, ns[2].ID)
	}
}

// A count of 0 asks for 40.
func TestGetNotificationsDefaultCount(t *testing.T) {
	c, fx := fakex.NewClient(t)
	fx.On("notifications/all.json", notificationsAllJSON)
	if _, err := Get(context.Background(), c, NotificationsAll, 0, ""); err != nil {
		t.Fatal(err)
	}
	if q := fx.Last("notifications/all.json").Query; q["count"] != "40" {
		t.Errorf("query = %v", q)
	}
}
