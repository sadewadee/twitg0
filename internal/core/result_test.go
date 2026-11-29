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

func TestResultBuffered(t *testing.T) {
	r := NewResult([]int{1, 2, 3, 4, 5}, 2, "next", "", nil)
	if b := r.Buffered(); len(b) != 3 || b[0] != 3 || b[2] != 5 {
		t.Fatalf("Buffered = %v", b)
	}
	r.Buffered()[0] = 99
	if r.Buffered()[0] != 3 {
		t.Error("Buffered must return a copy")
	}
	if b := NewResult([]int{1}, 5, "", "", nil).Buffered(); len(b) != 0 {
		t.Errorf("nothing buffered, got %v", b)
	}
}
