package twitg0

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Group is a group direct message conversation.
type Group struct {
	ID string
	// Name is "" until somebody names the group.
	Name string
	// Members are the current participants. X can quietly admit fewer
	// accounts than were asked for when the group was created, so check
	// this rather than assuming everyone made it in.
	Members []*User

	// Raw is the conversation timeline the group was built from.
	Raw map[string]any `json:"-"`

	client *Client
}

func newGroup(c *Client, groupID string, data map[string]any) *Group {
	timeline := getMap(data, "conversation_timeline")
	// A group only gets a `name` once somebody sets one, and the id is
	// missing from `conversations` entirely until the timeline settles.
	conversation := getMap(timeline, "conversations", groupID)
	g := &Group{client: c, Raw: data, ID: groupID, Name: getStr(conversation, "name")}

	// `users` holds everyone who appeared anywhere in the fetched slice of
	// the timeline - authors of system log entries, people who already
	// left. The actual roster is `participants` on the conversation.
	users := getMap(timeline, "users")
	var ids []string
	if participants := getSlice(conversation, "participants"); len(participants) > 0 {
		for _, p := range participants {
			ids = append(ids, getStr(p, "user_id"))
		}
	} else {
		ids = sortedKeys(users)
	}
	for _, id := range ids {
		if u := getMap(users, id); u != nil {
			g.Members = append(g.Members, newUser(c, buildUserData(u)))
		}
	}
	return g
}

func (g *Group) String() string { return `<Group id="` + g.ID + `">` }

// GetHistory fetches the messages of the group, see GetGroupDMHistory.
func (g *Group) GetHistory(ctx context.Context, maxID string) (*Result[*GroupMessage], error) {
	if g.client == nil {
		return nil, errDetached
	}
	return g.client.GetGroupDMHistory(ctx, g.ID, maxID)
}

// AddMembers adds users to the group.
func (g *Group) AddMembers(ctx context.Context, userIDs []string) error {
	if g.client == nil {
		return errDetached
	}
	return g.client.AddMembersToGroup(ctx, g.ID, userIDs)
}

// ChangeName renames the group. Name keeps its value until Update.
func (g *Group) ChangeName(ctx context.Context, name string) error {
	if g.client == nil {
		return errDetached
	}
	return g.client.ChangeGroupName(ctx, g.ID, name)
}

// SendMessage sends a message to the group, see SendDMToGroup.
func (g *Group) SendMessage(ctx context.Context, text string, opts *SendDMOptions) (*GroupMessage, error) {
	if g.client == nil {
		return nil, errDetached
	}
	return g.client.SendDMToGroup(ctx, g.ID, text, opts)
}

// Update refreshes the name and the members in place.
func (g *Group) Update(ctx context.Context) error {
	if g.client == nil {
		return errDetached
	}
	fresh, err := g.client.GetGroup(ctx, g.ID)
	if err != nil {
		return err
	}
	*g = *fresh
	return nil
}

// GroupMessage is a direct message sent to a group. It has everything a
// Message has - RecipientID is always "" - and answers and reacts in the
// group rather than in a one-to-one conversation.
type GroupMessage struct {
	Message
	// GroupID is the conversation id of the group.
	GroupID string
}

func newGroupMessage(c *Client, data map[string]any, senderID, groupID string) *GroupMessage {
	m := &GroupMessage{Message: *newMessage(c, data, senderID, ""), GroupID: groupID}
	m.groupID = groupID
	return m
}

func (m *GroupMessage) String() string { return `<GroupMessage id="` + m.ID + `">` }

// Group fetches the group the message was sent to.
func (m *GroupMessage) Group(ctx context.Context) (*Group, error) {
	if m.client == nil {
		return nil, errDetached
	}
	return m.client.GetGroup(ctx, m.GroupID)
}

// Reply answers the message in its group. mediaID is optional, see
// SendDMOptions.
func (m *GroupMessage) Reply(ctx context.Context, text, mediaID string) (*GroupMessage, error) {
	if m.client == nil {
		return nil, errDetached
	}
	return m.client.SendDMToGroup(ctx, m.GroupID, text, &SendDMOptions{MediaID: mediaID, ReplyTo: m.ID})
}

// AddReaction reacts to the message with an emoji.
func (m *GroupMessage) AddReaction(ctx context.Context, emoji string) error {
	if m.client == nil {
		return errDetached
	}
	return m.client.AddReactionToMessage(ctx, m.ID, m.GroupID, emoji)
}

// RemoveReaction removes an emoji reaction from the message.
func (m *GroupMessage) RemoveReaction(ctx context.Context, emoji string) error {
	if m.client == nil {
		return errDetached
	}
	return m.client.RemoveReactionFromMessage(ctx, m.ID, m.GroupID, emoji)
}

// CreateGroup creates a group conversation by sending its first message.
//
// X has no separate "create group" call: a DM addressed to more than one
// recipient becomes a group. With a single recipient it is just an ordinary
// one-to-one conversation, so pass at least two ids. mediaID is optional.
func (c *Client) CreateGroup(ctx context.Context, userIDs []string, text, mediaID string) (*Group, error) {
	if len(userIDs) == 0 {
		return nil, errors.New("twitg0: userIDs must not be empty")
	}
	resp, err := c.dmNew(ctx, text, mediaID, vars{"recipient_ids": strings.Join(userIDs, ",")})
	if err != nil {
		return nil, err
	}
	var conversationID string
	for _, e := range getSlice(resp, "entries") {
		// As in twifork the last message entry decides.
		if message := getMap(e, "message"); len(message) > 0 {
			conversationID = getStr(message, "conversation_id")
		}
	}
	if conversationID == "" {
		// The answer to a new group describes that one conversation.
		if ids := sortedKeys(getMap(resp, "conversations")); len(ids) > 0 {
			conversationID = ids[0]
		}
	}
	if conversationID == "" {
		return nil, newErr(ErrTwitter, "X did not return a conversation for the new group")
	}
	return c.GetGroup(ctx, conversationID)
}

// SendDMToGroup sends a message to a group. opts may be nil.
func (c *Client) SendDMToGroup(ctx context.Context, groupID, text string, opts *SendDMOptions) (*GroupMessage, error) {
	data, err := c.dmSend(ctx, groupID, text, opts)
	if err != nil {
		return nil, err
	}
	sender := getStr(data, "sender_id")
	if sender == "" {
		// twifork takes the first entry of the `users` object here, an order
		// X does not guarantee and a Go map does not keep. We sent it; the
		// lookup is memoised and only a fallback, so its failure must not
		// turn a delivered message into an error.
		sender, _ = c.UserID(ctx)
	}
	return newGroupMessage(c, data, sender, groupID), nil
}

// GetGroupDMHistory fetches the messages of a group, newest first. maxID,
// when not "", asks for messages older than that id; Result.Next does that
// for you.
func (c *Client) GetGroupDMHistory(ctx context.Context, groupID, maxID string) (*Result[*GroupMessage], error) {
	data, last, err := c.dmMessages(ctx, groupID, maxID)
	if err != nil {
		return nil, err
	}
	messages := make([]*GroupMessage, len(data))
	for i, d := range data {
		messages[i] = newGroupMessage(c, d, getStr(d, "sender_id"), groupID)
	}
	return dmPage(messages, last, func(ctx context.Context, cur string) (*Result[*GroupMessage], error) {
		return c.GetGroupDMHistory(ctx, groupID, cur)
	}), nil
}

// GetGroup fetches a group by id.
func (c *Client) GetGroup(ctx context.Context, groupID string) (*Group, error) {
	resp, err := c.dmConversation(ctx, groupID, "")
	if err != nil {
		return nil, err
	}
	return newGroup(c, groupID, getMap(resp)), nil
}

// AddMembersToGroup adds users to a group. It succeeds on any 2xx answer,
// like the other DM mutations: see AddReactionToMessage.
func (c *Client) AddMembersToGroup(ctx context.Context, groupID string, userIDs []string) error {
	// A nil slice would be sent as null.
	_, _, err := c.gqlPost(ctx, gqlAddParticipantsMutation,
		vars{"addedParticipants": append([]string{}, userIDs...), "conversationId": groupID}, nil, nil)
	return err
}

// ChangeGroupName renames a group.
func (c *Client) ChangeGroupName(ctx context.Context, groupID, name string) error {
	_, _, err := c.post(ctx, fmt.Sprintf(v11ConversationUpdateName, groupID),
		&call{Header: c.formHeaders(), Form: url.Values{"name": {name}}})
	return err
}
