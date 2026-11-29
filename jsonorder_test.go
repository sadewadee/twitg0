package twitg0

import (
	"bytes"
	"encoding/json"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestDecodeJSONMatchesEncodingJSON(t *testing.T) {
	docs := []string{
		`{"b":1,"a":[1,2.5,"x",true,null,{"z":{},"y":[]}],"c":"d","b":2}`,
		`[]`, `"s"`, `12345678901234567890`, `null`,
		` {"data":{"user":{"result":{"rest_id":"1","legacy":{"name":"n"}}}}} trailing`,
	}
	for _, doc := range docs {
		got, err := decodeJSON([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(doc)))
		dec.UseNumber()
		var want any
		if err := dec.Decode(&want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %#v\nwant %#v", doc, got, want)
		}
	}
	for _, bad := range []string{``, `{`, `{"a":}`, `[1,`, `{"a":1]`} {
		if _, err := decodeJSON([]byte(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestFindFirstFollowsDocumentOrder(t *testing.T) {
	// Alphabetically "a_promoted" sorts first; in the document it comes last.
	v, err := decodeJSON([]byte(`{"z_organic":{"tweet":"organic"},"m":{"tweet":"middle"},"a_promoted":{"tweet":"promoted"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := findFirst(v, "tweet"); got != "organic" {
		t.Errorf("findFirst = %v, want organic", got)
	}
	all := findAll(v, "tweet", false)
	if !reflect.DeepEqual(all, []any{"organic", "middle", "promoted"}) {
		t.Errorf("findAll = %v", all)
	}
	// Keys added after decoding come last, sorted.
	m := v.(map[string]any)
	m["b_added"] = map[string]any{"tweet": "added"}
	if got := orderedKeys(m); !reflect.DeepEqual(got, []string{"z_organic", "m", "a_promoted", "b_added"}) {
		t.Errorf("orderedKeys = %v", got)
	}
	// Maps built in code fall back to sorted order.
	if got := findFirst(map[string]any{"b": map[string]any{"k": 2}, "a": map[string]any{"k": 1}}, "k"); got != 1 {
		t.Errorf("findFirst on a literal = %v", got)
	}
}

func TestKeyOrdersAreReleased(t *testing.T) {
	size := func() int {
		keyOrders.Lock()
		defer keyOrders.Unlock()
		return len(keyOrders.m)
	}
	before := size()
	for range 1000 {
		if _, err := decodeJSON([]byte(`{"a":1,"b":{"c":1,"d":2}}`)); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for size() > before+100 {
		if time.Now().After(deadline) {
			t.Fatalf("key orders not released: %d entries (started with %d)", size(), before)
		}
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
}
