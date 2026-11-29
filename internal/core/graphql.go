package core

import (
	"context"

	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Mutate sends a GraphQL mutation whose answer carries nothing worth
// returning. X can report a refusal with status 200 and an `errors` array
// next to empty data or a null result; those must not read as success.
// Errors next to a result are a nested field failing, not the mutation.
func (s *Session) Mutate(ctx context.Context, endpoint string, v, feats Vars, fallback string) error {
	resp, _, err := s.GQLPost(ctx, endpoint, v, feats, nil)
	if err != nil {
		return err
	}
	errs := jsonx.Slice(resp, "errors")
	if len(errs) == 0 {
		return nil
	}
	for _, result := range jsonx.Map(resp, "data") {
		if result != nil {
			return nil
		}
	}
	return BodyError(errs, ErrTwitter, fallback)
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
