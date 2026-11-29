package core

import (
	"context"
	"testing"
)

func TestResultOverflow(t *testing.T) {
	fetched := 0
	var fetch PageFunc[int]
	fetch = func(_ context.Context, cursor string) (*Result[int], error) {
		fetched++
		return NewResult([]int{6, 7}, 2, "", "", fetch), nil
	}
	r := NewResult([]int{1, 2, 3, 4, 5}, 2, "next", "", fetch)
	var got []int
	for v, err := range r.All(context.Background()) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	if len(got) != 7 || fetched != 1 {
		t.Fatalf("got %v after %d fetches", got, fetched)
	}
}
