package login

import (
	"context"
	"net/http"
	"net/url"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// Flow is one run of X's onboarding task flow: each ExecuteTask posts the
// answers to the current subtask and keeps X's reply, whose flow_token
// carries the run forward.
type Flow struct {
	// GuestToken authenticates the flow before the account is logged in.
	GuestToken string
	// Response is X's last reply.
	Response map[string]any

	c *twitg0.Client
}

// NewFlow starts a flow for c under a guest token.
func NewFlow(c *twitg0.Client, guestToken string) *Flow {
	return &Flow{c: c, GuestToken: guestToken}
}

// ExecuteTask posts subtask inputs to the onboarding task endpoint. data
// is merged into the body (the first call carries the flow's
// input_flow_data there) and params go on the URL (flow_name on the first
// call); either may be nil.
func (f *Flow) ExecuteTask(ctx context.Context, data map[string]any, params url.Values, subtaskInputs ...map[string]any) error {
	body := map[string]any{}
	for k, v := range data {
		body[k] = v
	}
	if token := f.Token(); token != "" {
		body["flow_token"] = token
	}
	inputs := make([]any, len(subtaskInputs))
	for i, in := range subtaskInputs {
		inputs[i] = in
	}
	body["subtask_inputs"] = inputs

	s := core.From(f.c)
	h := http.Header{}
	h.Set("X-Guest-Token", f.GuestToken)
	h.Set("Authorization", "Bearer "+api.Token)
	h.Set("Content-Type", "application/json")
	if ct0 := s.Cookie("ct0"); ct0 != "" {
		h.Set("X-Csrf-Token", ct0)
		h.Set("X-Twitter-Auth-Type", "OAuth2Session")
	}
	resp, _, err := s.Post(ctx, api.V11OnboardingTask, &core.Call{Header: h, JSON: body, Query: params})
	if err != nil {
		return err
	}
	f.Response = jsonx.Map(resp)
	return nil
}

// SSOInit announces a single-sign-on provider to the flow, as the web app
// does before asking for the identifier.
func (f *Flow) SSOInit(ctx context.Context, provider string) error {
	s := core.From(f.c)
	h := s.Headers()
	h.Del("X-Twitter-Active-User")
	h.Del("X-Twitter-Auth-Type")
	h.Set("X-Guest-Token", f.GuestToken)
	_, _, err := s.Post(ctx, api.V11OnboardingSsoInit, &core.Call{Header: h, JSON: map[string]any{"provider": provider}})
	return err
}

// Token is the flow token of the last reply, or "".
func (f *Flow) Token() string { return jsonx.Str(f.Response, "flow_token") }

// TaskID is the id of the subtask X asks for next, or "" when none is left.
func (f *Flow) TaskID() string { return jsonx.Str(f.Response, "subtasks", 0, "subtask_id") }
