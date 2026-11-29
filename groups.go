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
func (g *Group) GetHistory(ctx context.Context, maxID string) (*Result[*Message], error) {
	return g.client.GetGroupDMHistory(ctx, g.ID, maxID)
}

// AddMembers adds users to the group.
func (g *Group) AddMembers(ctx context.Context, userIDs []string) error {
	return g.client.AddMembersToGroup(ctx, g.ID, userIDs)
}

// Rename changes the name of the group.
func (g *Group) Rename(ctx context.Context, name string) error {
	if err := g.client.ChangeGroupName(ctx, g.ID, name); err != nil {
		return err
	}
	g.Name = name
	return nil
}

// SendMessage sends a message to the group, see SendDMToGroup.
func (g *Group) SendMessage(ctx context.Context, text, mediaID, replyTo string) (*Message, error) {
	return g.client.SendDMToGroup(ctx, g.ID, text, mediaID, replyTo)
}

// Update refreshes the name and the members in place.
func (g *Group) Update(ctx context.Context) error {
	fresh, err := g.client.GetGroup(ctx, g.ID)
	if err != nil {
		return err
	}
	*g = *fresh
	return nil
}

// Group fetches the group a group message was sent to.
func (m *Message) Group(ctx context.Context) (*Group, error) {
	if m.GroupID == "" {
		return nil, errors.New("twitg0: this message was not sent to a group")
	}
	return m.client.GetGroup(ctx, m.GroupID)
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
		if has(e, "message") {
			conversationID = getStr(e, "message", "conversation_id")
			break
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

// SendDMToGroup sends a message to a group. mediaID and replyTo (the id of
// the message being answered) are optional: pass "" for none.
func (c *Client) SendDMToGroup(ctx context.Context, groupID, text, mediaID, replyTo string) (*Message, error) {
	data, err := c.dmSend(ctx, groupID, text, mediaID, replyTo)
	if err != nil {
		return nil, err
	}
	sender := getStr(data, "sender_id")
	if sender == "" {
		// We sent it; the lookup is memoised and only a fallback, so its
		// failure must not turn a delivered message into an error.
		sender, _ = c.UserID(ctx)
	}
	m := newMessage(c, data, sender, "")
	m.GroupID = groupID
	return m, nil
}

// GetGroupDMHistory fetches the messages of a group, newest first. maxID,
// when not "", asks for messages older than that id; Result.Next does that
// for you.
func (c *Client) GetGroupDMHistory(ctx context.Context, groupID, maxID string) (*Result[*Message], error) {
	return c.dmHistory(ctx, groupID, groupID, maxID, func(ctx context.Context, cur string) (*Result[*Message], error) {
		return c.GetGroupDMHistory(ctx, groupID, cur)
	})
}

// GetGroup fetches a group by id.
func (c *Client) GetGroup(ctx context.Context, groupID string) (*Group, error) {
	resp, err := c.dmConversation(ctx, groupID, "")
	if err != nil {
		return nil, err
	}
	return newGroup(c, groupID, getMap(resp)), nil
}

// AddMembersToGroup adds users to a group.
func (c *Client) AddMembersToGroup(ctx context.Context, groupID string, userIDs []string) error {
	if len(userIDs) == 0 {
		return errors.New("twitg0: userIDs must not be empty")
	}
	resp, _, err := c.gqlPost(ctx, gqlAddParticipantsMutation,
		vars{"addedParticipants": userIDs, "conversationId": groupID}, nil, nil)
	if err != nil {
		return err
	}
	return fatalBodyError(resp, "", "")
}

// ChangeGroupName renames a group.
func (c *Client) ChangeGroupName(ctx context.Context, groupID, name string) error {
	_, _, err := c.post(ctx, fmt.Sprintf(v11ConversationUpdateName, groupID),
		&call{Header: c.formHeaders(), Form: url.Values{"name": {name}}})
	return err
}
