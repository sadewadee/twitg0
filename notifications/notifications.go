package notifications

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/tweets"
	"github.com/sadewadee/twitg0/users"
)

// NotificationType selects the tab Get reads.
type NotificationType string

const (
	NotificationsAll      NotificationType = "All"
	NotificationsVerified NotificationType = "Verified" // from verified accounts only
	NotificationsMentions NotificationType = "Mentions"
)

var notificationEndpoints = map[string]string{
	"all":      api.V11NotificationsAll,
	"verified": api.V11NotificationsVerified,
	"mentions": api.V11NotificationsMentions,
}

// Notification is an entry of the notifications timeline.
type Notification struct {
	ID          string
	TimestampMs int64          // unix milliseconds; see Time
	Icon        map[string]any // icon descriptor, e.g. {"id": "heart_icon"}
	Message     string         // e.g. "Gopher liked your post"; "" for a mention
	Tweet       *tweets.Tweet  // the tweet concerned, nil when there is none
	FromUser    *users.User    // the (first) account behind it, nil when there is none

	// Raw is the payload the notification was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func newNotification(c *twitg0.Client, data map[string]any, tweet *tweets.Tweet, from *users.User) *Notification {
	return &Notification{
		client: c, Raw: data, Tweet: tweet, FromUser: from,
		ID:          jsonx.Str(data, "id"),
		TimestampMs: jsonx.Int(data, "timestampMs"),
		Icon:        jsonx.Map(data, "icon"),
		Message:     jsonx.Str(data, "message", "text"),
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

// Get fetches a page of the logged in account's notifications, in the order
// X lists them (newest first); a count of 0 asks for 40. The Mentions tab
// carries tweets rather than notifications proper: each comes back as a
// Notification with an empty Message around the mentioning tweet.
//
// Tweet and FromUser are nil when the notification concerns none, and also
// when X left the object it points at out of the response.
func Get(ctx context.Context, c *twitg0.Client, typ NotificationType, count int, cursor string) (*twitg0.Result[*Notification], error) {
	kind := strings.ToLower(string(typ))
	endpoint, ok := notificationEndpoints[kind]
	if !ok {
		return nil, fmt.Errorf("twitg0: invalid notification type %q; expected one of All, Verified, Mentions", typ)
	}
	count = core.CountOr(count, 40)
	q := url.Values{"count": {strconv.Itoa(count)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	resp, _, err := core.From(c).Get(ctx, endpoint, &core.Call{Query: q})
	if err != nil {
		return nil, err
	}

	global := jsonx.Map(resp, "globalObjects")
	usersList := map[string]*users.User{}
	for id, data := range jsonx.Map(global, "users") {
		if m, ok := data.(map[string]any); ok {
			usersList[id] = users.ParseV11(c, m)
		}
	}
	tweetsList := map[string]*tweets.Tweet{}
	for id, data := range jsonx.Map(global, "tweets") {
		if m, ok := data.(map[string]any); ok {
			tweetsList[id] = tweets.ParseV11(c, m, usersList[jsonx.Str(m, "user_id_str")])
		}
	}
	// `timeline` is searched first so that nothing inside globalObjects can
	// pass for the entry list.
	entries := jsonx.FindFirstSlice(jsonx.Dig(resp, "timeline"), "entries")
	if entries == nil {
		entries = jsonx.FindFirstSlice(resp, "entries")
	}

	var notifications []*Notification
	if raw := jsonx.Map(global, "notifications"); raw != nil {
		for _, key := range jsonx.OrderedKeys(raw) {
			m, ok := raw[key].(map[string]any)
			if !ok {
				continue
			}
			actions := jsonx.Map(m, "template", "aggregateUserActionsV1")
			notifications = append(notifications, newNotification(c, m,
				tweetsList[jsonx.Str(actions, "targetObjects", 0, "tweet", "id")],
				usersList[jsonx.Str(actions, "fromUsers", 0, "user", "id")]))
		}
		// X sends the notifications as an object, in the order the timeline
		// shows them. The timeline entries name the notifications in that
		// order and are what decides it; any the entries do not name
		// follow, in the order of the object.
		notificationSort(notifications, entries)
	} else if kind == "mentions" {
		// The Mentions timeline omits the `notifications` key entirely: the
		// mention / reply tweets are referenced by `tweet-*` timeline entries
		// and stored in globalObjects.tweets alongside context tweets. Only
		// the entry tweets are mentions, not the whole object map.
		seen := map[string]bool{}
		for _, entry := range entries {
			id, isTweet := strings.CutPrefix(jsonx.Str(entry, "entryId"), "tweet-")
			tweet := tweetsList[id]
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
		if strings.HasPrefix(jsonx.Str(entry, "entryId"), "cursor-bottom") {
			// Read by path first; the search is for a layout without it.
			if next = jsonx.Str(entry, "content", "operation", "cursor", "value"); next == "" {
				next, _ = jsonx.FindFirst(entry, "value").(string)
			}
			break
		}
	}
	// X treats count as a hint on this endpoint too; newResult keeps the
	// surplus for Next.
	return core.NewResult(notifications, count, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*Notification], error) {
		return Get(ctx, c, typ, count, cur)
	}), nil
}

// notificationSort puts notifications in the order the timeline entries name
// them (an entry id "notification-<id>", or the id in the entry's
// notification item). The ones no entry names stay behind them, in their
// original order.
func notificationSort(ns []*Notification, entries []any) {
	rank := map[string]int{}
	for _, entry := range entries {
		id := jsonx.Str(entry, "content", "item", "content", "notification", "id")
		if id == "" {
			id, _ = strings.CutPrefix(jsonx.Str(entry, "entryId"), "notification-")
		}
		if _, seen := rank[id]; id != "" && !seen {
			rank[id] = len(rank)
		}
	}
	sort.SliceStable(ns, func(i, j int) bool {
		ra, okA := rank[ns[i].ID]
		rb, okB := rank[ns[j].ID]
		switch {
		case okA && okB:
			return ra < rb
		case okA != okB:
			return okA
		}
		return false
	})
}
