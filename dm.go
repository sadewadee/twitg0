package twitg0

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
)

// Message is a direct message, in a one-to-one conversation or in a group.
type Message struct {
	ID          string
	Time        string // unix time in milliseconds, as X sends it; see SentAt
	Text        string
	SenderID    string
	RecipientID string // "" for a group message
	// GroupID is the conversation id of the group the message was sent to,
	// "" for a one-to-one message.
	GroupID string
	// Attachment is the attachment object keyed by kind (photo, video,
	// animated_gif, card, tweet), nil when there is none.
	Attachment map[string]any
	// ReplyData is the message this one replies to, carried inline by X;
	// nil for a new message.
	ReplyData map[string]any

	// Raw is the message_data payload the message was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newMessage(c *Client, data map[string]any, senderID, recipientID string) *Message {
	return &Message{
		client: c, Raw: data,
		ID:          getStr(data, "id"),
		Time:        getStr(data, "time"),
		Text:        getStr(data, "text"),
		SenderID:    senderID,
		RecipientID: recipientID,
		Attachment:  getMap(data, "attachment"),
		ReplyData:   getMap(data, "reply_data"),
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
	for _, k := range sortedKeys(m.Attachment) {
		if u := firstNonEmpty(getStr(m.Attachment, k, "media_url_https"), getStr(m.Attachment, k, "media_url")); u != "" {
			return u
		}
	}
	return ""
}

// RepliedToID is the id of the message this one replies to, or "".
func (m *Message) RepliedToID() string { return getStr(m.ReplyData, "id") }

// RepliedToText is the text of the message this one replies to, or "".
func (m *Message) RepliedToText() string { return getStr(m.ReplyData, "text") }

func (m *Message) String() string { return `<Message id="` + m.ID + `">` }

// DownloadAttachment downloads the media attached to the message.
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
	h := m.client.headers()
	h.Del("Content-Type")
	resp, err := m.client.send(ctx, http.MethodGet, u, h, nil, true)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{Kind: statusKind(resp.StatusCode), StatusCode: resp.StatusCode, Message: "attachment unavailable at " + u, Header: resp.Header}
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
	if m.GroupID != "" {
		return m.GroupID, nil
	}
	partner, me, err := m.partnerID(ctx)
	if err != nil {
		return "", err
	}
	return partner + "-" + me, nil
}

// Reply answers the message in its conversation. mediaID is optional, see
// SendDM.
func (m *Message) Reply(ctx context.Context, text, mediaID string) (*Message, error) {
	if m.GroupID != "" {
		return m.client.SendDMToGroup(ctx, m.GroupID, text, mediaID, m.ID)
	}
	partner, _, err := m.partnerID(ctx)
	if err != nil {
		return nil, err
	}
	return m.client.SendDM(ctx, partner, text, mediaID, m.ID)
}

// AddReaction reacts to the message with an emoji.
func (m *Message) AddReaction(ctx context.Context, emoji string) error {
	id, err := m.conversationID(ctx)
	if err != nil {
		return err
	}
	return m.client.AddReactionToMessage(ctx, m.ID, id, emoji)
}

// RemoveReaction removes an emoji reaction from the message.
func (m *Message) RemoveReaction(ctx context.Context, emoji string) error {
	id, err := m.conversationID(ctx)
	if err != nil {
		return err
	}
	return m.client.RemoveReactionFromMessage(ctx, m.ID, id, emoji)
}

// Delete deletes the message.
func (m *Message) Delete(ctx context.Context) error {
	return m.client.DeleteDM(ctx, m.ID)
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

	client *Client
}

func newConversation(c *Client, data map[string]any, myID string) *Conversation {
	cv := &Conversation{
		client: c, Raw: data,
		ID:              getStr(data, "conversation_id"),
		Type:            getStr(data, "type"),
		Name:            getStr(data, "name"),
		LastReadEventID: getStr(data, "last_read_event_id"),
		Trusted:         getBool(data, "trusted"),
		Muted:           getBool(data, "muted"),
	}
	for _, p := range getSlice(data, "participants") {
		cv.ParticipantIDs = append(cv.ParticipantIDs, getStr(p, "user_id"))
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
func (cv *Conversation) GetHistory(ctx context.Context, maxID string) (*Result[*Message], error) {
	// GetDMHistory takes the partner's user id and assembles the
	// conversation id itself, so it must not be handed ID; route by type.
	if cv.IsGroup {
		return cv.client.GetGroupDMHistory(ctx, cv.ID, maxID)
	}
	return cv.client.GetDMHistory(ctx, cv.PartnerID, maxID)
}

// Delete removes the conversation from the inbox, see DeleteDMConversation.
func (cv *Conversation) Delete(ctx context.Context) error {
	return cv.client.DeleteDMConversation(ctx, cv.ID)
}

// dmGQLError reports a GraphQL answer that carries errors and nothing else.
// The DM mutations answer 200 either way, and there is no response object
// to hand back for the caller to inspect.
func dmGQLError(resp any) error {
	errs := fatalErrors(resp, "")
	if errs == nil {
		return nil
	}
	if err := errorFromBody(errs); err != nil {
		return err
	}
	code := int(getInt(errs, 0, "code"))
	if code == 0 {
		code = int(getInt(errs, 0, "extensions", "code"))
	}
	return &APIError{Kind: ErrTwitter, Code: code, Message: getStr(errs, 0, "message")}
}

// dmNew posts to dm/new2.json; extra carries the addressing fields.
func (c *Client) dmNew(ctx context.Context, text, mediaID string, extra vars) (any, error) {
	body := merge(vars{
		"cards_platform":      "Web-12",
		"dm_users":            false,
		"include_cards":       1,
		"include_quote_count": true,
		"text":                text,
	}, extra)
	if mediaID != "" {
		body["media_id"] = mediaID
	}
	resp, _, err := c.post(ctx, v11DmNew, &call{JSON: body})
	return resp, err
}

// dmSend sends a message into an existing conversation and returns the
// message_data of the message X created.
func (c *Client) dmSend(ctx context.Context, conversationID, text, mediaID, replyTo string) (map[string]any, error) {
	extra := vars{"conversation_id": conversationID, "recipient_ids": false}
	if replyTo != "" {
		extra["reply_to_dm_id"] = replyTo
	}
	resp, err := c.dmNew(ctx, text, mediaID, extra)
	if err != nil {
		return nil, err
	}
	for _, e := range getSlice(resp, "entries") {
		if data := getMap(e, "message", "message_data"); data != nil {
			return data, nil
		}
	}
	if data := findFirstMap(resp, "message_data"); data != nil {
		return data, nil
	}
	return nil, newErr(ErrTwitter, "X accepted the request but returned no message")
}

// dmConversation fetches one page of a conversation timeline.
func (c *Client) dmConversation(ctx context.Context, conversationID, maxID string) (any, error) {
	q := url.Values{}
	q.Set("context", "FETCH_DM_CONVERSATION_HISTORY")
	q.Set("include_conversation_info", "true")
	if maxID != "" {
		q.Set("max_id", maxID)
	}
	resp, _, err := c.get(ctx, fmt.Sprintf(v11DmConversation, conversationID), &call{Query: q})
	return resp, err
}

// dmHistory reads the messages of a conversation page. The page is paged by
// max_id, which is the id of its oldest message.
func (c *Client) dmHistory(ctx context.Context, conversationID, groupID, maxID string, fetch pageFunc[*Message]) (*Result[*Message], error) {
	resp, err := c.dmConversation(ctx, conversationID, maxID)
	if err != nil {
		return nil, err
	}
	var messages []*Message
	for _, e := range getSlice(resp, "conversation_timeline", "entries") {
		// A conversation timeline also carries non-message entries such as
		// trust_conversation, which have no `message` key at all.
		data := getMap(e, "message", "message_data")
		if data == nil {
			continue
		}
		m := newMessage(c, data, getStr(data, "sender_id"), getStr(data, "recipient_id"))
		m.GroupID = groupID
		messages = append(messages, m)
	}
	if len(messages) == 0 {
		return emptyResult[*Message](), nil
	}
	return newResult(messages, 0, messages[len(messages)-1].ID, "", fetch), nil
}

// SendDM sends a direct message to a user. mediaID (from the media upload)
// and replyTo (the id of the message being answered) are optional: pass ""
// for none.
func (c *Client) SendDM(ctx context.Context, userID, text, mediaID, replyTo string) (*Message, error) {
	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	data, err := c.dmSend(ctx, userID+"-"+me, text, mediaID, replyTo)
	if err != nil {
		return nil, err
	}
	// When X leaves the ids out, they are the ones this call was made with.
	// Reading them off the order of the `users` object instead is not
	// reliable - a flipped pair makes Reply answer yourself.
	return newMessage(c, data,
		firstNonEmpty(getStr(data, "sender_id"), me),
		firstNonEmpty(getStr(data, "recipient_id"), userID)), nil
}

func (c *Client) dmReaction(ctx context.Context, endpoint, messageID, conversationID, emoji string) error {
	resp, _, err := c.gqlPost(ctx, endpoint, vars{
		"messageId":      messageID,
		"conversationId": conversationID,
		"reactionTypes":  []string{"Emoji"},
		"emojiReactions": []string{emoji},
	}, nil, nil)
	if err != nil {
		return err
	}
	return dmGQLError(resp)
}

// AddReactionToMessage adds an emoji reaction to a message. conversationID
// is the group id, or "partnerID-yourID" for a one-to-one conversation.
func (c *Client) AddReactionToMessage(ctx context.Context, messageID, conversationID, emoji string) error {
	return c.dmReaction(ctx, gqlUserDmReactionMutationAddMutation, messageID, conversationID, emoji)
}

// RemoveReactionFromMessage removes an emoji reaction from a message.
// conversationID is the group id, or "partnerID-yourID" for a one-to-one
// conversation.
func (c *Client) RemoveReactionFromMessage(ctx context.Context, messageID, conversationID, emoji string) error {
	return c.dmReaction(ctx, gqlUserDmReactionMutationRemoveMutation, messageID, conversationID, emoji)
}

// DeleteDM deletes a direct message.
func (c *Client) DeleteDM(ctx context.Context, messageID string) error {
	resp, _, err := c.gqlPost(ctx, gqlDmMessageDeleteMutation, vars{"messageId": messageID}, nil, nil)
	if err != nil {
		return err
	}
	return dmGQLError(resp)
}

// GetDMHistory fetches the messages exchanged with a user, newest first.
// maxID, when not "", asks for messages older than that id; Result.Next
// does that for you.
func (c *Client) GetDMHistory(ctx context.Context, userID, maxID string) (*Result[*Message], error) {
	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	return c.dmHistory(ctx, userID+"-"+me, "", maxID, func(ctx context.Context, cur string) (*Result[*Message], error) {
		return c.GetDMHistory(ctx, userID, cur)
	})
}

// dmRecency is the value X orders the inbox by. Ordering by
// last_read_event_id instead would rank by how far the reader has caught up
// and sink the conversations with unread messages. The ids are snowflakes,
// but nothing guarantees they parse; an odd value sorts last.
func dmRecency(conversation map[string]any) int64 {
	for _, key := range []string{"sort_timestamp", "sort_event_id"} {
		if n, ok := lookupInt(conversation, key); ok {
			return n
		}
	}
	return 0
}

// GetDMInbox lists the conversations of the direct message inbox - not
// their contents - most recent first. Pass "" as cursor for the first page
// and use Result.Next for the following ones.
func (c *Client) GetDMInbox(ctx context.Context, cursor string) (*Result[*Conversation], error) {
	q := url.Values{}
	q.Set("nsfw_filtering_enabled", "false")
	q.Set("filter_low_quality", "false")
	q.Set("include_quality", "all")
	q.Set("include_groups", "true")
	q.Set("include_inbox_timelines", "true")
	q.Set("include_ext_media_color", "true")
	q.Set("supports_reactions", "true")
	endpoint := v11DmInbox
	if cursor != "" {
		// inbox_initial_state only ever serves the first page: given a
		// cursor it returns the identical conversations, so walking the
		// inbox that way loops forever. inbox_timeline is the endpoint that
		// pages, and it refuses without a max_id (400, code 214).
		endpoint = fmt.Sprintf(v11DmInboxTimeline, "trusted")
		q.Set("max_id", cursor)
	}
	resp, _, err := c.get(ctx, endpoint, &call{Query: q})
	if err != nil {
		return nil, err
	}
	// inbox_timeline is how the web app's paging endpoint names its
	// envelope, with status and min_entry_id directly inside it.
	var state map[string]any
	for _, key := range []string{"inbox_initial_state", "user_events", "inbox_timeline"} {
		if state = getMap(resp, key); len(state) > 0 {
			break
		}
	}

	me, err := c.UserID(ctx)
	if err != nil {
		return nil, err
	}
	conversations := getMap(state, "conversations")
	results := make([]*Conversation, 0, len(conversations))
	for _, id := range sortedKeys(conversations) {
		if data := getMap(conversations, id); data != nil {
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
	timelines := getMap(state, "inbox_timelines")
	trusted := getMap(timelines, "trusted")
	var atEnd bool
	switch {
	case len(trusted) > 0:
		atEnd = getStr(trusted, "status") == "AT_END"
	case has(state, "status"):
		atEnd = getStr(state, "status") == "AT_END"
	default:
		atEnd = len(timelines) == 0
	}
	var next string
	if !atEnd {
		next = firstNonEmpty(getStr(trusted, "min_entry_id"), getStr(state, "min_entry_id"))
	}
	return newResult(results, 0, next, "", c.GetDMInbox), nil
}

// DeleteDMConversation removes a conversation (Conversation.ID) from the
// inbox. It only clears it for this account - the other participants keep
// their copy, which is how X itself behaves.
func (c *Client) DeleteDMConversation(ctx context.Context, conversationID string) error {
	_, _, err := c.post(ctx, fmt.Sprintf(v11DeleteConversation, conversationID), &call{Header: c.formHeaders()})
	return err
}
