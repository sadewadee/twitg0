package tweets

import "testing"

func TestParseTombstone(t *testing.T) {
	tb := ParseTombstone(nil, "20", map[string]any{
		"__typename": "TweetTombstone",
		"tombstone":  map[string]any{"text": map[string]any{"text": "This Post was deleted by the Post author."}},
	})
	if tb.ID != "20" || tb.Text != "This Post was deleted by the Post author." || tb.String() != `<TweetTombstone id="20">` {
		t.Errorf("%+v", tb)
	}
	if inner := ParseTombstone(nil, "21", map[string]any{"text": map[string]any{"text": "withheld"}}); inner.Text != "withheld" {
		t.Errorf("inner object: %+v", inner)
	}
	// The parsers still drop tombstones, as the reference does.
	if FromData(nil, map[string]any{"result": map[string]any{"__typename": "TweetTombstone"}}) != nil {
		t.Error("a tombstone must parse to nil")
	}
}
