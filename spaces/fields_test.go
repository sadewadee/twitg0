package spaces

import "testing"

func TestSpaceKeepsEveryPart(t *testing.T) {
	sp := newSpace(map[string]any{
		"metadata":     map[string]any{"rest_id": "1X", "title": "Go"},
		"participants": map[string]any{"total": 3.0},
		"sharings":     map[string]any{"items": []any{map[string]any{"sharing_id": "s1"}}},
	})
	if sp.Metadata["title"] != "Go" || sp.Participants["total"] != 3.0 || len(sp.Sharings) != 1 {
		t.Errorf("parts: %+v", sp)
	}
	// Missing parts read as empty, never nil, as the dicts upstream do.
	for name, m := range map[string]map[string]any{"host": sp.Host, "chat": sp.Chat, "tweet": sp.Tweet, "broadcast": sp.Broadcast} {
		if m == nil {
			t.Errorf("%s is nil", name)
		}
	}
	if len(sp.SharingIDs) != 1 || sp.SharingIDs[0] != "s1" {
		t.Errorf("sharing ids: %v", sp.SharingIDs)
	}
}
