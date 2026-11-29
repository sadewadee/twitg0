package lists

import (
	"context"
	"strings"
	"testing"

	"github.com/sadewadee/twitg0/internal/fakex"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

func TestGetUserLists(t *testing.T) {
	c, fx := fakex.NewClient(t)
	ctx := context.Background()
	fx.On("/CombinedLists?", `{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"type":"TimelineAddEntries","entries":[
	 {"entryId":"list-10","content":{"itemContent":{"itemType":"TimelineTwitterList","list":{"id_str":"10","name":"Gophers","member_count":3}}}},
	 {"entryId":"list-11","content":{"itemContent":{"itemType":"TimelineTwitterList","list":{"id_str":"11"}}}},
	 {"entryId":"list-12","content":{"itemContent":{"itemType":"TimelineTwitterList"}}},
	 {"entryId":"cursor-bottom-1","content":{"value":"LB"}}
	]}]}}}}}}`)
	page, err := GetUserLists(ctx, c, "42", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Len() != 1 || page.Items[0].ID != "10" || page.Items[0].Name != "Gophers" || page.NextCursor != "LB" ||
		jsonx.Int(page.Items[0].Raw, "member_count") != 3 {
		t.Fatalf("bad page: %+v", page)
	}
	if v := fx.Last("/CombinedLists?").Query["variables"]; !strings.Contains(v, `"userId":"42"`) || !strings.Contains(v, `"count":100`) {
		t.Errorf("variables = %s", v)
	}
	if _, err = page.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if v := fx.Last("/CombinedLists?").Query["variables"]; !strings.Contains(v, `"cursor":"LB"`) {
		t.Errorf("next variables = %s", v)
	}
}
