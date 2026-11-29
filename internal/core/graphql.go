package core

import (
	"context"

	"github.com/sadewadee/twitg0/internal/api"
)

// Mutate sends a GraphQL mutation whose answer carries nothing worth
// returning. Any 200 answer is a success, as it is in twifork, which hands
// the response back without looking inside: X also answers 200 with an
// `errors` array ("already liked", "already bookmarked") when the mutation
// changed nothing. Only a failed request is an error.
func (s *Session) Mutate(ctx context.Context, endpoint string, v, feats Vars) error {
	_, _, err := s.GQLPost(ctx, endpoint, v, feats, nil)
	return err
}

// CountOr applies a page-size default: Go has no default arguments, so a
// count <= 0 means "what twifork would send" for that call.
func CountOr(count, def int) int {
	if count <= 0 {
		return def
	}
	return count
}

// SearchTimeline runs a search and returns the raw response. product is
// "Top", "Latest", "Media", "People" or "Lists".
func (s *Session) SearchTimeline(ctx context.Context, query, product string, count int, cursor string) (any, error) {
	v := Vars{
		"rawQuery":              query,
		"count":                 count,
		"querySource":           "typed_query",
		"product":               product,
		"withGrokTranslatedBio": true,
	}
	if cursor != "" {
		v["cursor"] = cursor
	}
	resp, _, err := s.GQLGet(ctx, api.GQLSearchTimeline, v, api.SearchTimelineFeatures, nil)
	return resp, err
}
