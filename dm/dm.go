package dm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
)

// SendOptions are the optional parts of a direct message. A nil pointer
// sends a plain text message.
type SendOptions struct {
	// MediaID attaches an uploaded media (see media.Upload).
	MediaID string
	// ReplyTo is the id of the message being answered.
	ReplyTo string
}

// Message is a direct message in a one-to-one conversation. Messages sent to
// a group are GroupMessage values.
type Message struct {
	ID          string
	Time        string // unix time in milliseconds, as X sends it; see SentAt
	Text        string
	SenderID    string
	RecipientID string // "" when X did not say, and for a group message
	// Attachment is the attachment object keyed by kind (photo, video,
	// animated_gif, card, tweet), nil when there is none.
	Attachment map[string]any
	// ReplyData is the message this one replies to, carried inline by X;
	// nil for a new message.
	ReplyData map[string]any

	// Raw is the message_data payload the message was built from.
	Raw map[string]any `json:"-"`

	// groupID is set on the Message inside a GroupMessage, so that a group
	// message handed out as a plain Message (Conversation.GetHistory) still
	// replies and reacts in its group.
	groupID string

	client *twitg0.Client
}

func newMessage(c *twitg0.Client, data map[string]any, senderID, recipientID string) *Message {
	return &Message{
		client: c, Raw: data,
		ID:          jsonx.Str(data, "id"),
		Time:        jsonx.Str(data, "time"),
		Text:        jsonx.Str(data, "text"),
		SenderID:    senderID,
		RecipientID: recipientID,
		Attachment:  jsonx.Map(data, "attachment"),
		ReplyData:   jsonx.Map(data, "reply_data"),
	}
}

// SentAt parses Time; the zero time when it is missing.
func (m *Message) SentAt() time.Time {
	ms, err := strconv.ParseInt(m.Time, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// AttachmentURL is the direct media URL of the attachment, or "". It is not
// publicly fetchable - use DownloadAttachment.
func (m *Message) AttachmentURL() string {
	for _, k := range jsonx.SortedKeys(m.Attachment) {
		if u := jsonx.FirstNonEmpty(jsonx.Str(m.Attachment, k, "media_url_https"), jsonx.Str(m.Attachment, k, "media_url")); u != "" {
			return u
		}
	}
	return ""
}

// RepliedToID is the id of the message this one replies to, or "".
func (m *Message) RepliedToID() string { return jsonx.Str(m.ReplyData, "id") }

// RepliedToText is the text of the message this one replies to, or "".
func (m *Message) RepliedToText() string { return jsonx.Str(m.ReplyData, "text") }

func (m *Message) String() string { return `<Message id="` + m.ID + `">` }

// DownloadAttachment downloads the media attached to the message.
//
// As in twifork the HTTP status is not looked at: when X refuses the
// download, what comes back is the body of that refusal.
//
// The attachment URL points at ton.twitter.com, which is not a public CDN:
// without the session cookies it answers 302 and no bytes, and without the
// bearer headers the redirect target answers 404. So the request carries
// both and follows the redirect.
func (m *Message) DownloadAttachment(ctx context.Context) ([]byte, error) {
	u := m.AttachmentURL()
	if u == "" {
		return nil, errors.New("twitg0: this message has no attachment")
	}
	if m.client == nil {
		return nil, errors.New("twitg0: this object is not attached to a client")
	}
	h := core.From(m.client).Headers()
	h.Del("Content-Type")
	resp, err := core.From(m.client).Send(ctx, http.MethodGet, u, h, nil, true)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// partnerID is the other side of a one-to-one message, next to our own id.
func (m *Message) partnerID(ctx context.Context) (partner, me string, err error) {
	if me, err = m.client.UserID(ctx); err != nil {
		return "", "", err
	}
	partner = m.SenderID
	if me == m.SenderID {
		partner = m.RecipientID
	}
	if partner == "" {
		return "", "", errors.New("twitg0: the message does not say who the other participant is")
	}
	return partner, me, nil
}

// conversationID is the id reactions address the message's conversation by.
func (m *Message) conversationID(ctx context.Context) (string, error) {
	if m.groupID != "" {
		return m.groupID, nil
	}
	partner, me, err := m.partnerID(ctx)
	if err != nil {
		return "", err
	}
	return partner + "-" + me, nil
}

// Reply answers the message in its conversation. mediaID is optional, see
// SendOptions.
func (m *Message) Reply(ctx context.Context, text, mediaID string) (*Message, error) {
	opts := &SendOptions{MediaID: mediaID, ReplyTo: m.ID}
	if m.groupID != "" {
		sent, err := SendToGroup(ctx, m.client, m.groupID, text, opts)
		if err != nil {
			return nil, err
		}
		return &sent.Message, nil
	}
	partner, _, err := m.partnerID(ctx)
	if err != nil {
		return nil, err
	}
	return Send(ctx, m.client, partner, text, opts)
}

// AddReaction reacts to the message with an emoji.
func (m *Message) AddReaction(ctx context.Context, emoji string) error {
	id, err := m.conversationID(ctx)
	if err != nil {
		return err
	}
	return AddReaction(ctx, m.client, m.ID, id, emoji)
}

// RemoveReaction removes an emoji reaction from the message.
func (m *Message) RemoveReaction(ctx context.Context, emoji string) error {
	id, err := m.conversationID(ctx)
	if err != nil {
		return err
	}
	return RemoveReaction(ctx, m.client, m.ID, id, emoji)
}

// Delete deletes the message.
func (m *Message) Delete(ctx context.Context) error {
	return Delete(ctx, m.client, m.ID)
}

// Conversation is one entry of the direct message inbox.
type Conversation struct {
	// ID is the conversation id. For a one-to-one conversation it is the
	// two participant ids sorted and joined with a dash - not "partner-you",
	// so the partner cannot be read off its position; use PartnerID.
	ID string
	// Type is "ONE_TO_ONE" or "GROUP_DM" (X does not use the bare word
	// "GROUP"). Test IsGroup rather than comparing this string.
	Type string
	// Name is the group name, "" for a one-to-one conversation or a group
	// nobody named.
	Name string
	// ParticipantIDs lists everyone in the conversation. A conversation
	// with yourself lists you once.
	ParticipantIDs []string
	// PartnerID is the other participant of a one-to-one conversation, or
	// your own id for a conversation with yourself. "" for a group.
	PartnerID       string
	LastReadEventID string
	// Trusted is false for a conversation still sitting in message requests.
	Trusted bool
	Muted   bool
	IsGroup bool

	// Raw is the conversation object as X sent it.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func newConversation(c *twitg0.Client, data map[string]any, myID string) *Conversation {
	cv := &Conversation{
		client: c, Raw: data,
		ID:              jsonx.Str(data, "conversation_id"),
		Type:            jsonx.Str(data, "type"),
		Name:            jsonx.Str(data, "name"),
		LastReadEventID: jsonx.Str(data, "last_read_event_id"),
		Trusted:         jsonx.Bool(data, "trusted"),
		Muted:           jsonx.Bool(data, "muted"),
	}
	for _, p := range jsonx.Slice(data, "participants") {
		cv.ParticipantIDs = append(cv.ParticipantIDs, jsonx.Str(p, "user_id"))
	}
	// X labels group conversations GROUP_DM, not GROUP - matching the bare
	// word would silently treat every group as one-to-one.
	cv.IsGroup = strings.HasPrefix(cv.Type, "GROUP")
	if myID != "" && !cv.IsGroup {
		// A conversation with yourself lists exactly one participant - you -
		// so there is no "other" id to find.
		cv.PartnerID = myID
		for _, p := range cv.ParticipantIDs {
			if p != myID {
				cv.PartnerID = p
				break
			}
		}
	}
	return cv
}

func (cv *Conversation) String() string { return `<Conversation id="` + cv.ID + `">` }

// GetHistory fetches the messages of the conversation; maxID, when not "",
// asks for messages older than that id.
//
// twifork returns GroupMessage objects for a group conversation, which are
// Messages there too. Here every item is a *Message; the ones of a group
// still reply and react in the group. GetGroupHistory with the id returns
// the GroupMessage values themselves.
func (cv *Conversation) GetHistory(ctx context.Context, maxID string) (*twitg0.Result[*Message], error) {
	// GetHistory takes the partner's user id and assembles the
	// conversation id itself, so it must not be handed ID; route by type.
	if !cv.IsGroup {
		return GetHistory(ctx, cv.client, cv.PartnerID, maxID)
	}
	data, last, err := dmMessages(ctx, cv.client, cv.ID, maxID)
	if err != nil {
		return nil, err
	}
	messages := make([]*Message, len(data))
	for i, d := range data {
		messages[i] = &newGroupMessage(cv.client, d, jsonx.Str(d, "sender_id"), cv.ID).Message
	}
	return dmPage(messages, last, cv.GetHistory), nil
}

// Delete removes the conversation from the inbox, see DeleteConversation.
func (cv *Conversation) Delete(ctx context.Context) error {
	return DeleteConversation(ctx, cv.client, cv.ID)
}

// dmNew posts to dm/new2.json; extra carries the addressing fields.
func dmNew(ctx context.Context, c *twitg0.Client, text, mediaID string, extra core.Vars) (any, error) {
	body := core.Merge(core.Vars{
		"cards_platform":      "Web-12",
		"dm_users":            false,
		"include_cards":       1,
		"include_quote_count": true,
		"text":                text,
	}, extra)
	if mediaID != "" {
		body["media_id"] = mediaID
	}
	resp, _, err := core.From(c).Post(ctx, api.V11DmNew, &core.Call{JSON: body})
	return resp, err
}

// dmSend sends a message into an existing conversation and returns the
// message_data of the message X created.
func dmSend(ctx context.Context, c *twitg0.Client, conversationID, text string, opts *SendOptions) (map[string]any, error) {
	if opts == nil {
		opts = &SendOptions{}
	}
	extra := core.Vars{"conversation_id": conversationID, "recipient_ids": false}
	if opts.ReplyTo != "" {
		extra["reply_to_dm_id"] = opts.ReplyTo
	}
	resp, err := dmNew(ctx, c, text, opts.MediaID, extra)
	if err != nil {
		return nil, err
	}
	for _, e := range jsonx.Slice(resp, "entries") {
		if data := jsonx.Map(e, "message", "message_data"); data != nil {
			return data, nil
		}
	}
	if data := jsonx.FindFirstMap(resp, "message_data"); data != nil {
		return data, nil
	}
	return nil, core.NewErr(twitg0.ErrTwitter, "X accepted the request but returned no message")
}

// dmConversation fetches one page of a conversation timeline.
func dmConversation(ctx context.Context, c *twitg0.Client, conversationID, maxID string) (any, error) {
	q := url.Values{}
	q.Set("context", "FETCH_DM_CONVERSATION_HISTORY")
	q.Set("include_conversation_info", "true")
	if maxID != "" {
		q.Set("max_id", maxID)
	}
	resp, _, err := core.From(c).Get(ctx, fmt.Sprintf(api.V11DmConversation, conversationID), &core.Call{Query: q})
	return resp, err
}

// dmMessages reads the message_data of every message on one page of a
// conversation, and the id of the last (oldest) one: the max_id the next
// page is asked for by.
func dmMessages(ctx context.Context, c *twitg0.Client, conversationID, maxID string) (data []map[string]any, last string, err error) {
	resp, err := dmConversation(ctx, c, conversationID, maxID)
	if err != nil {
		return nil, "", err
	}
	for _, e := range jsonx.Slice(resp, "conversation_timeline", "entries") {
		// A conversation timeline also carries non-message entries such as
		// trust_conversation, which have no `message` key at all.
		if d := jsonx.Map(e, "message", "message_data"); d != nil {
			data = append(data, d)
			last = jsonx.Str(d, "id")
		}
	}
	return data, last, nil
}

// dmPage wraps one page of messages; an empty page ends the walk.
func dmPage[T any](messages []T, last string, fetch core.PageFunc[T]) *twitg0.Result[T] {
	if len(messages) == 0 {
		return core.EmptyResult[T]()
	}
	return core.NewResult(messages, 0, last, "", fetch)
}

// Send sends a direct message to a user. opts may be nil.
func Send(ctx context.Context, c *twitg0.Client, userID, text string, opts *SendOptions) (*Message, error) {
	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	data, err := dmSend(ctx, c, userID+"-"+me, text, opts)
	if err != nil {
		return nil, err
	}
	// When X leaves the ids out, they are the ones this call was made with.
	// Reading them off the order of the `users` object instead is not
	// reliable - a flipped pair makes Reply answer yourself.
	return newMessage(c, data,
		jsonx.FirstNonEmpty(jsonx.Str(data, "sender_id"), me),
		jsonx.FirstNonEmpty(jsonx.Str(data, "recipient_id"), userID)), nil
}

func dmReaction(ctx context.Context, c *twitg0.Client, endpoint, messageID, conversationID, emoji string) error {
	_, _, err := core.From(c).GQLPost(ctx, endpoint, core.Vars{
		"messageId":      messageID,
		"conversationId": conversationID,
		"reactionTypes":  []string{"Emoji"},
		"emojiReactions": []string{emoji},
	}, nil, nil)
	return err
}

// AddReaction adds an emoji reaction to a message. conversationID
// is the group id, or "partnerID-yourID" for a one-to-one conversation.
//
// Like the other DM mutations it succeeds on any 2xx answer, also one whose
// body carries `errors` (reacting twice, for instance): twifork hands that
// response back unread.
func AddReaction(ctx context.Context, c *twitg0.Client, messageID, conversationID, emoji string) error {
	return dmReaction(ctx, c, api.GQLUserDmReactionMutationAddMutation, messageID, conversationID, emoji)
}

// RemoveReaction removes an emoji reaction from a message.
// conversationID is the group id, or "partnerID-yourID" for a one-to-one
// conversation.
func RemoveReaction(ctx context.Context, c *twitg0.Client, messageID, conversationID, emoji string) error {
	return dmReaction(ctx, c, api.GQLUserDmReactionMutationRemoveMutation, messageID, conversationID, emoji)
}

// Delete deletes a direct message.
func Delete(ctx context.Context, c *twitg0.Client, messageID string) error {
	_, _, err := core.From(c).GQLPost(ctx, api.GQLDmMessageDeleteMutation, core.Vars{"messageId": messageID}, nil, nil)
	return err
}

// GetHistory fetches the messages exchanged with a user, newest first.
// maxID, when not "", asks for messages older than that id; Result.Next
// does that for you.
func GetHistory(ctx context.Context, c *twitg0.Client, userID, maxID string) (*twitg0.Result[*Message], error) {
	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	data, last, err := dmMessages(ctx, c, userID+"-"+me, maxID)
	if err != nil {
		return nil, err
	}
	messages := make([]*Message, len(data))
	for i, d := range data {
		messages[i] = newMessage(c, d, jsonx.Str(d, "sender_id"), jsonx.Str(d, "recipient_id"))
	}
	return dmPage(messages, last, func(ctx context.Context, cur string) (*twitg0.Result[*Message], error) {
		return GetHistory(ctx, c, userID, cur)
	}), nil
}

// dmRecency is the value X orders the inbox by. Ordering by
// last_read_event_id instead would rank by how far the reader has caught up
// and sink the conversations with unread messages. The ids are snowflakes,
// but nothing guarantees they parse; an odd value sorts last.
func dmRecency(conversation map[string]any) int64 {
	for _, key := range []string{"sort_timestamp", "sort_event_id"} {
		if n, ok := jsonx.LookupInt(conversation, key); ok {
			return n
		}
	}
	return 0
}

// GetInbox lists the conversations of the direct message inbox - not
// their contents - most recent first. Pass "" as cursor for the first page
// and use Result.Next for the following ones.
func GetInbox(ctx context.Context, c *twitg0.Client, cursor string) (*twitg0.Result[*Conversation], error) {
	q := url.Values{}
	q.Set("nsfw_filtering_enabled", "false")
	q.Set("filter_low_quality", "false")
	q.Set("include_quality", "all")
	q.Set("include_groups", "true")
	q.Set("include_inbox_timelines", "true")
	q.Set("include_ext_media_color", "true")
	q.Set("supports_reactions", "true")
	endpoint := api.V11DmInbox
	if cursor != "" {
		// inbox_initial_state only ever serves the first page: given a
		// cursor it returns the identical conversations, so walking the
		// inbox that way loops forever. inbox_timeline is the endpoint that
		// pages, and it refuses without a max_id (400, code 214).
		endpoint = fmt.Sprintf(api.V11DmInboxTimeline, "trusted")
		q.Set("max_id", cursor)
	}
	resp, _, err := core.From(c).Get(ctx, endpoint, &core.Call{Query: q})
	if err != nil {
		return nil, err
	}
	// inbox_timeline is how the web app's paging endpoint names its
	// envelope, with status and min_entry_id directly inside it.
	var state map[string]any
	for _, key := range []string{"inbox_initial_state", "user_events", "inbox_timeline"} {
		if state = jsonx.Map(resp, key); len(state) > 0 {
			break
		}
	}

	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	conversations := jsonx.Map(state, "conversations")
	results := make([]*Conversation, 0, len(conversations))
	for _, id := range jsonx.SortedKeys(conversations) {
		if data := jsonx.Map(conversations, id); data != nil {
			results = append(results, newConversation(c, data, me))
		}
	}
	// X sorts the inbox by recency, but conversations arrive as an object,
	// so that order has to be rebuilt.
	sort.SliceStable(results, func(i, j int) bool {
		return dmRecency(results[i].Raw) > dmRecency(results[j].Raw)
	})

	// X hands back a `cursor` on every inbox response, including the last
	// one, and it is not a paging token. The end of the inbox is announced
	// by the timeline status, and the next page is asked for by max_id: the
	// oldest entry of this one.
	timelines := jsonx.Map(state, "inbox_timelines")
	trusted := jsonx.Map(timelines, "trusted")
	var atEnd bool
	switch {
	case len(trusted) > 0:
		atEnd = jsonx.Str(trusted, "status") == "AT_END"
	case jsonx.Has(state, "status"):
		atEnd = jsonx.Str(state, "status") == "AT_END"
	default:
		atEnd = len(timelines) == 0
	}
	var next string
	if !atEnd {
		next = jsonx.FirstNonEmpty(jsonx.Str(trusted, "min_entry_id"), jsonx.Str(state, "min_entry_id"))
	}
	return core.NewResult(results, 0, next, "", func(ctx context.Context, cur string) (*twitg0.Result[*Conversation], error) {
		return GetInbox(ctx, c, cur)
	}), nil
}

// DeleteConversation removes a conversation (Conversation.ID) from the
// inbox. It only clears it for this account - the other participants keep
// their copy, which is how X itself behaves.
func DeleteConversation(ctx context.Context, c *twitg0.Client, conversationID string) error {
	_, _, err := core.From(c).Post(ctx, fmt.Sprintf(api.V11DeleteConversation, conversationID), &core.Call{Header: core.From(c).FormHeaders()})
	return err
}
