package twitg0

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// NotificationType selects the tab GetNotifications reads.
type NotificationType string

const (
	NotificationsAll      NotificationType = "All"
	NotificationsVerified NotificationType = "Verified" // from verified accounts only
	NotificationsMentions NotificationType = "Mentions"
)

var notificationEndpoints = map[string]string{
	"all":      v11NotificationsAll,
	"verified": v11NotificationsVerified,
	"mentions": v11NotificationsMentions,
}

// Notification is an entry of the notifications timeline.
type Notification struct {
	ID          string
	TimestampMs int64          // unix milliseconds; see Time
	Icon        map[string]any // icon descriptor, e.g. {"id": "heart_icon"}
	Message     string         // e.g. "Gopher liked your post"; "" for a mention
	Tweet       *Tweet         // the tweet concerned, nil when there is none
	FromUser    *User          // the (first) account behind it, nil when there is none

	// Raw is the payload the notification was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newNotification(c *Client, data map[string]any, tweet *Tweet, from *User) *Notification {
	return &Notification{
		client: c, Raw: data, Tweet: tweet, FromUser: from,
		ID:          getStr(data, "id"),
		TimestampMs: getInt(data, "timestampMs"),
		Icon:        getMap(data, "icon"),
		Message:     getStr(data, "message", "text"),
	}
}

// Time is TimestampMs as a time; the zero time when it is missing.
func (n *Notification) Time() time.Time {
	if n.TimestampMs == 0 {
		return time.Time{}
	}
	return time.UnixMilli(n.TimestampMs)
}

func (n *Notification) String() string { return `<Notification id="` + n.ID + `">` }

// notificationEpochMs is the origin of snowflake ids, in unix milliseconds.
const notificationEpochMs = 1288834974657

// GetNotifications fetches a page of the logged in account's notifications,
// newest first; a count of 0 asks for 40. The Mentions tab carries tweets
// rather than notifications proper: each comes back as a Notification with
// an empty Message around the mentioning tweet.
//
// Tweet and FromUser are nil when the notification concerns none, and also
// when X left the object it points at out of the response.
func (c *Client) GetNotifications(ctx context.Context, typ NotificationType, count int, cursor string) (*Result[*Notification], error) {
	kind := strings.ToLower(string(typ))
	endpoint, ok := notificationEndpoints[kind]
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid notification type %q; expected one of All, Verified, Mentions", typ)
	}
	count = blcCount(count, 40)
	q := url.Values{"count": {strconv.Itoa(count)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	resp, _, err := c.get(ctx, endpoint, &call{Query: q})
	if err != nil {
		return nil, err
	}

	global := getMap(resp, "globalObjects")
	users := map[string]*User{}
	for id, data := range getMap(global, "users") {
		if m, ok := data.(map[string]any); ok {
			users[id] = newUser(c, buildUserData(m))
		}
	}
	tweets := map[string]*Tweet{}
	for id, data := range getMap(global, "tweets") {
		if m, ok := data.(map[string]any); ok {
			tweets[id] = newTweet(c, buildTweetData(m), users[getStr(m, "user_id_str")])
		}
	}
	// `timeline` is searched first so that nothing inside globalObjects can
	// pass for the entry list.
	entries := findFirstSlice(dig(resp, "timeline"), "entries")
	if entries == nil {
		entries = findFirstSlice(resp, "entries")
	}

	var notifications []*Notification
	if raw := getMap(global, "notifications"); raw != nil {
		for _, data := range raw {
			m, ok := data.(map[string]any)
			if !ok {
				continue
			}
			actions := getMap(m, "template", "aggregateUserActionsV1")
			notifications = append(notifications, newNotification(c, m,
				tweets[getStr(actions, "targetObjects", 0, "tweet", "id")],
				users[getStr(actions, "fromUsers", 0, "user", "id")]))
		}
		// X sends the notifications as an object, in the order the timeline
		// shows them, and a Go map keeps no order. The timeline entries name
		// the notifications in that order; any the entries do not name
		// follow, newest first.
		notificationSort(notifications, entries)
	} else if kind == "mentions" {
		// The Mentions timeline omits the `notifications` key entirely: the
		// mention / reply tweets are referenced by `tweet-*` timeline entries
		// and stored in globalObjects.tweets alongside context tweets. Only
		// the entry tweets are mentions, not the whole object map.
		seen := map[string]bool{}
		for _, entry := range entries {
			id, isTweet := strings.CutPrefix(getStr(entry, "entryId"), "tweet-")
			tweet := tweets[id]
			if !isTweet || tweet == nil || seen[id] {
				continue
			}
			seen[id] = true
			data := map[string]any{"id": tweet.ID, "icon": map[string]any{}, "message": map[string]any{"text": ""}}
			// Tweet ids are snowflakes: the creation time is in the id, with
			// no need to parse locale-formatted text.
			if n, err := strconv.ParseInt(tweet.ID, 10, 64); err == nil {
				data["timestampMs"] = strconv.FormatInt(n>>22+notificationEpochMs, 10)
			}
			notifications = append(notifications, newNotification(c, data, tweet, tweet.User))
		}
	}

	// X omits the bottom cursor on the last page; next then stays empty and
	// the walk ends.
	var next string
	for _, entry := range entries {
		if strings.HasPrefix(getStr(entry, "entryId"), "cursor-bottom") {
			// Read by path first; the search is for a layout without it.
			if next = getStr(entry, "content", "operation", "cursor", "value"); next == "" {
				next, _ = findFirst(entry, "value").(string)
			}
			break
		}
	}
	// X treats count as a hint on this endpoint too; newResult keeps the
	// surplus for Next.
	return newResult(notifications, count, next, "", func(ctx context.Context, cur string) (*Result[*Notification], error) {
		return c.GetNotifications(ctx, typ, count, cur)
	}), nil
}

// notificationSort puts notifications in the order the timeline entries
// name them (an entry id "notification-<id>", or the id in the entry's
// notification item). The ones no entry names go last, newest first.
func notificationSort(ns []*Notification, entries []any) {
	rank := map[string]int{}
	for _, entry := range entries {
		id := getStr(entry, "content", "item", "content", "notification", "id")
		if id == "" {
			id, _ = strings.CutPrefix(getStr(entry, "entryId"), "notification-")
		}
		if _, seen := rank[id]; id != "" && !seen {
			rank[id] = len(rank)
		}
	}
	sort.SliceStable(ns, func(i, j int) bool {
		a, b := ns[i], ns[j]
		ra, okA := rank[a.ID]
		rb, okB := rank[b.ID]
		switch {
		case okA && okB:
			return ra < rb
		case okA != okB:
			return okA
		case a.TimestampMs != b.TimestampMs:
			return a.TimestampMs > b.TimestampMs
		}
		return a.ID > b.ID
	})
}
