package fakex

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Response builders shared by the tests of several packages.

func BlcCursorEntry(entryID, value string) string {
	return `{"entryId":"` + entryID + `","content":{"value":"` + value + `"}}`
}

// BlcTimeline wraps entries into a timeline response.
func BlcTimeline(entries ...string) string {
	return `{"data":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[` +
		strings.Join(entries, ",") + `]}]}}}`
}

func BlcTweetEntry(entryID, id string) string {
	return `{"entryId":"` + entryID + `","content":{"itemContent":{"tweet_results":{"result":` + BlcTweetResult(id, "") + `}}}}`
}

// BlcTweetResult is a minimal tweet result; extra is spliced in as further
// members (start it with a comma).
func BlcTweetResult(id, extra string) string {
	return `{"__typename":"Tweet","rest_id":"` + id + `",
	 "core":{"user_results":{"result":{"rest_id":"9","core":{"screen_name":"gopher"}}}},
	 "legacy":{"full_text":"tweet ` + id + `"}` + extra + `}`
}

// BlcWantVars asserts the GraphQL variables of a call: the query parameter
// of a GET, the body member of a POST.
func BlcWantVars(t *testing.T, call Call, want string) {
	t.Helper()
	raw := call.Query["variables"]
	if call.Method == "POST" {
		var body struct {
			Variables json.RawMessage `json:"variables"`
			QueryID   string          `json:"queryId"`
		}
		if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
			t.Fatalf("bad body %q: %v", call.Body, err)
		}
		if body.QueryID == "" || !strings.Contains(call.URL, "/"+body.QueryID+"/") {
			t.Errorf("queryId %q does not match %s", body.QueryID, call.URL)
		}
		raw = string(body.Variables)
	}
	var got, exp any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("bad variables %q: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(want), &exp); err != nil {
		t.Fatalf("bad expectation %q: %v", want, err)
	}
	if !reflect.DeepEqual(got, exp) {
		url, _, _ := strings.Cut(call.URL, "?")
		t.Errorf("%s %s\nvariables = %s\n     want = %s", call.Method, url, raw, want)
	}
}

// TweetReadCursorJSON is a cursor entry in the flat (current) shape.
func TweetReadCursorJSON(entryID, value string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineCursor","value":%q}}`, entryID, value)
}

// TweetReadEntryJSON is a stand-alone timeline entry.
func TweetReadEntryJSON(entryID, itemContent string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineItem","itemContent":%s}}`, entryID, itemContent)
}

// TweetReadItemContentJSON is the itemContent of a tweet; display may be "".
func TweetReadItemContentJSON(id, userID, display string) string {
	return fmt.Sprintf(`{"itemType":"TimelineTweet","tweet_results":{"result":%s},"tweetDisplayType":%q}`,
		TweetReadResultJSON(id, userID), display)
}

// TweetReadModuleItemJSON is one item of a module.
func TweetReadModuleItemJSON(entryID, itemContent string) string {
	return fmt.Sprintf(`{"entryId":%q,"item":{"itemContent":%s}}`, entryID, itemContent)
}

// TweetReadModuleJSON is a module entry; extra is spliced into its content
// (e.g. `,"metadata":{...}`).
func TweetReadModuleJSON(entryID, extra string, items ...string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineModule","items":[%s]%s}}`,
		entryID, strings.Join(items, ","), extra)
}

// TweetReadResultJSON is a minimal GraphQL tweet result by user userID.
func TweetReadResultJSON(id, userID string) string {
	return fmt.Sprintf(`{"__typename":"Tweet","rest_id":%q,"core":{"user_results":{"result":`+
		`{"__typename":"User","rest_id":%q,"core":{"screen_name":%q}}}},"legacy":{"full_text":%q}}`,
		id, userID, "user"+userID, "text "+id)
}

// TweetReadVars decodes the GraphQL variables of a GET call.
func TweetReadVars(t *testing.T, call Call) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(call.Query["variables"]), &v); err != nil {
		t.Fatalf("variables %q: %v", call.Query["variables"], err)
	}
	return v
}

// UserJSON is a UserByScreenName / UserByRestId response for @gopher (id 42).
const UserJSON = `{"data":{"user":{"result":{"__typename":"User","rest_id":"42",
 "core":{"name":"Gopher","screen_name":"gopher","created_at":"Thu Feb 11 18:04:38 +0000 2010"},
 "relationship_counts":{"followers":7,"following":0},
 "legacy":{"followers_count":1,"friends_count":3,"listed_count":9,"description":"hi"}}}}}`

// UserResultJSON is a GraphQL user result for @screenName with the given
// legacy fields (a JSON object body without braces, may be "") and extra
// top-level fields (each starting with a comma, may be "").
func UserResultJSON(id, screenName, legacy, top string) string {
	if legacy != "" {
		legacy = "," + legacy
	}
	return fmt.Sprintf(`{"__typename":"User","rest_id":%q,"core":{"screen_name":%q,"name":%q}`+
		`,"legacy":{"screen_name":%q%s}%s}`, id, screenName, strings.ToUpper(screenName), screenName, legacy, top)
}

// UserEntryJSON is a timeline entry holding a user result.
func UserEntryJSON(entryID, result string) string {
	return fmt.Sprintf(`{"entryId":%q,"content":{"entryType":"TimelineTimelineItem","itemContent":`+
		`{"itemType":"TimelineUser","user_results":{"result":%s}}}}`, entryID, result)
}

// TweetByUserEntryJSON is a timeline entry holding tweet id by the user
// result given.
func TweetByUserEntryJSON(entryID, id, userResult string) string {
	return TweetReadEntryJSON(entryID, fmt.Sprintf(`{"itemType":"TimelineTweet","tweet_results":{"result":`+
		`{"__typename":"Tweet","rest_id":%q,"core":{"user_results":{"result":%s}},"legacy":{"full_text":%q}}}}`,
		id, userResult, "text "+id))
}

// SearchJSON is a SearchTimeline response with the given entries.
func SearchJSON(entries ...string) string {
	return `{"data":{"search_by_raw_query":{"search_timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[` +
		strings.Join(entries, ",") + `]}]}}}}}`
}
