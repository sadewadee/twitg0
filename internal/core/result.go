package core

import (
	"context"

	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Result is one page of items plus the means to fetch the pages around it.
//
// Paginate with Next, not by feeding NextCursor back into the method. X
// ignores count on most endpoints and hands back far more than was asked
// for; the surplus is buffered here and served by Next before another
// request goes out. NextCursor already points past that surplus, so calling
// the method again with it skips every buffered item.
//
// Stop on an empty page, not on an empty cursor: X hands a cursor back on an
// empty page too.
//
//	page, err := search.Tweets(ctx, client, "golang", search.Latest, 20, "")
//	for err == nil && len(page.Items) > 0 {
//	    ...
//	    page, err = page.Next(ctx)
//	}
type Result[T any] struct {
	Items          []T
	NextCursor     string
	PreviousCursor string

	fetchNext func(ctx context.Context) (*Result[T], error)
	fetchPrev func(ctx context.Context) (*Result[T], error)
	overflow  []T
	pageSize  int
}

type PageFunc[T any] func(ctx context.Context, cursor string) (*Result[T], error)

// NewResult builds a page. fetch is called with NextCursor / PreviousCursor
// to get the neighbouring pages; items beyond count are kept for Next.
func NewResult[T any](items []T, count int, next, prev string, fetch PageFunc[T]) *Result[T] {
	head, tail := jsonx.Limited(items, count)
	r := &Result[T]{Items: head, NextCursor: next, PreviousCursor: prev, overflow: tail, pageSize: count}
	if r.pageSize <= 0 {
		r.pageSize = len(head)
	}
	if fetch != nil {
		if next != "" {
			r.fetchNext = func(ctx context.Context) (*Result[T], error) { return fetch(ctx, next) }
		}
		if prev != "" {
			r.fetchPrev = func(ctx context.Context) (*Result[T], error) { return fetch(ctx, prev) }
		}
	}
	return r
}

func EmptyResult[T any]() *Result[T] { return &Result[T]{} }

// Len is the number of items on this page.
func (r *Result[T]) Len() int { return len(r.Items) }

// Buffered returns the items X sent beyond count, which Next serves before
// it makes another request. NextCursor points past them, so a stateless
// consumer - an HTTP bridge handing the cursor to its own client - must
// pass them on with Items or they are lost.
func (r *Result[T]) Buffered() []T { return append([]T(nil), r.overflow...) }

// Next returns the following page: buffered surplus first, then the network.
// It returns an empty page when there is nothing more.
func (r *Result[T]) Next(ctx context.Context) (*Result[T], error) {
	if len(r.overflow) > 0 {
		head, tail := jsonx.Limited(r.overflow, r.pageSize)
		return &Result[T]{
			Items: head, NextCursor: r.NextCursor, PreviousCursor: r.PreviousCursor,
			fetchNext: r.fetchNext, fetchPrev: r.fetchPrev, overflow: tail, pageSize: r.pageSize,
		}, nil
	}
	if r.fetchNext == nil {
		return EmptyResult[T](), nil
	}
	return r.fetchNext(ctx)
}

// Previous returns the preceding page, or an empty page when there is none.
func (r *Result[T]) Previous(ctx context.Context) (*Result[T], error) {
	if r.fetchPrev == nil {
		return EmptyResult[T](), nil
	}
	return r.fetchPrev(ctx)
}

// All walks every page starting at r and calls yield for each item until it
// returns false or the pages run out. Usable as a range-over-func iterator:
//
//	for tweet, err := range page.All(ctx) { ... }
func (r *Result[T]) All(ctx context.Context) func(yield func(T, error) bool) {
	return func(yield func(T, error) bool) {
		page := r
		for len(page.Items) > 0 {
			for _, it := range page.Items {
				if !yield(it, nil) {
					return
				}
			}
			next, err := page.Next(ctx)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			page = next
		}
	}
}
