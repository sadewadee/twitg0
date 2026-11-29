package dm

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/sadewadee/twitg0"
	"github.com/sadewadee/twitg0/internal/api"
	"github.com/sadewadee/twitg0/internal/core"
	"github.com/sadewadee/twitg0/internal/jsonx"
	"github.com/sadewadee/twitg0/users"
)

// Group is a group direct message conversation.
type Group struct {
	ID string
	// Name is "" until somebody names the group.
	Name string
	// Members are the current participants. X can quietly admit fewer
	// accounts than were asked for when the group was created, so check
	// this rather than assuming everyone made it in.
	Members []*users.User

	// Raw is the conversation timeline the group was built from.
	Raw map[string]any `json:"-"`

	client *twitg0.Client
}

func newGroup(c *twitg0.Client, groupID string, data map[string]any) *Group {
	timeline := jsonx.Map(data, "conversation_timeline")
	// A group only gets a `name` once somebody sets one, and the id is
	// missing from `conversations` entirely until the timeline settles.
	conversation := jsonx.Map(timeline, "conversations", groupID)
	g := &Group{client: c, Raw: data, ID: groupID, Name: jsonx.Str(conversation, "name")}

	// `users` holds everyone who appeared anywhere in the fetched slice of
	// the timeline - authors of system log entries, people who already
	// left. The actual roster is `participants` on the conversation.
	usersList := jsonx.Map(timeline, "users")
	var ids []string
	if participants := jsonx.Slice(conversation, "participants"); len(participants) > 0 {
		for _, p := range participants {
			ids = append(ids, jsonx.Str(p, "user_id"))
		}
	} else {
		ids = jsonx.SortedKeys(usersList)
	}
	for _, id := range ids {
		if u := jsonx.Map(usersList, id); u != nil {
			g.Members = append(g.Members, users.ParseV11(c, u))
		}
	}
	return g
}

func (g *Group) String() string { return `<Group id="` + g.ID + `">` }

// GetHistory fetches the messages of the group, see GetGroupHistory.
func (g *Group) GetHistory(ctx context.Context, maxID string) (*twitg0.Result[*GroupMessage], error) {
	return GetGroupHistory(ctx, g.client, g.ID, maxID)
}

// AddMembers adds users to the group.
func (g *Group) AddMembers(ctx context.Context, userIDs []string) error {
	return AddGroupMembers(ctx, g.client, g.ID, userIDs)
}

// ChangeName renames the group. Name keeps its value until Update.
func (g *Group) ChangeName(ctx context.Context, name string) error {
	return ChangeGroupName(ctx, g.client, g.ID, name)
}

// SendMessage sends a message to the group, see SendToGroup.
func (g *Group) SendMessage(ctx context.Context, text string, opts *SendOptions) (*GroupMessage, error) {
	return SendToGroup(ctx, g.client, g.ID, text, opts)
}

// Update refreshes the name and the members in place.
func (g *Group) Update(ctx context.Context) error {
	fresh, err := GetGroup(ctx, g.client, g.ID)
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

func newGroupMessage(c *twitg0.Client, data map[string]any, senderID, groupID string) *GroupMessage {
	m := &GroupMessage{Message: *newMessage(c, data, senderID, ""), GroupID: groupID}
	m.groupID = groupID
	return m
}

func (m *GroupMessage) String() string { return `<GroupMessage id="` + m.ID + `">` }

// Group fetches the group the message was sent to.
func (m *GroupMessage) Group(ctx context.Context) (*Group, error) {
	return GetGroup(ctx, m.client, m.GroupID)
}

// Reply answers the message in its group. mediaID is optional, see
// SendOptions.
func (m *GroupMessage) Reply(ctx context.Context, text, mediaID string) (*GroupMessage, error) {
	return SendToGroup(ctx, m.client, m.GroupID, text, &SendOptions{MediaID: mediaID, ReplyTo: m.ID})
}

// AddReaction reacts to the message with an emoji.
func (m *GroupMessage) AddReaction(ctx context.Context, emoji string) error {
	return AddReaction(ctx, m.client, m.ID, m.GroupID, emoji)
}

// RemoveReaction removes an emoji reaction from the message.
func (m *GroupMessage) RemoveReaction(ctx context.Context, emoji string) error {
	return RemoveReaction(ctx, m.client, m.ID, m.GroupID, emoji)
}

// CreateGroup creates a group conversation by sending its first message.
//
// X has no separate "create group" call: a DM addressed to more than one
// recipient becomes a group. With a single recipient it is just an ordinary
// one-to-one conversation, so pass at least two ids. mediaID is optional.
func CreateGroup(ctx context.Context, c *twitg0.Client, userIDs []string, text, mediaID string) (*Group, error) {
	if len(userIDs) == 0 {
		return nil, errors.New("twitg0: userIDs must not be empty")
	}
	resp, err := dmNew(ctx, c, text, mediaID, core.Vars{"recipient_ids": strings.Join(userIDs, ",")})
	if err != nil {
		return nil, err
	}
	var conversationID string
	for _, e := range jsonx.Slice(resp, "entries") {
		// As in twifork the last message entry decides.
		if message := jsonx.Map(e, "message"); len(message) > 0 {
			conversationID = jsonx.Str(message, "conversation_id")
		}
	}
	if conversationID == "" {
		// The answer to a new group describes that one conversation.
		if ids := jsonx.SortedKeys(jsonx.Map(resp, "conversations")); len(ids) > 0 {
			conversationID = ids[0]
		}
	}
	if conversationID == "" {
		return nil, core.NewErr(twitg0.ErrTwitter, "X did not return a conversation for the new group")
	}
	return GetGroup(ctx, c, conversationID)
}

// SendToGroup sends a message to a group. opts may be nil.
func SendToGroup(ctx context.Context, c *twitg0.Client, groupID, text string, opts *SendOptions) (*GroupMessage, error) {
	data, err := dmSend(ctx, c, groupID, text, opts)
	if err != nil {
		return nil, err
	}
	sender := jsonx.Str(data, "sender_id")
	if sender == "" {
		// We sent it; the lookup is memoised and only a fallback, so its
		// failure must not turn a delivered message into an error.
		sender, _ = c.UserID(ctx)
	}
	return newGroupMessage(c, data, sender, groupID), nil
}

// GetGroupHistory fetches the messages of a group, newest first. maxID,
// when not "", asks for messages older than that id; Result.Next does that
// for you.
func GetGroupHistory(ctx context.Context, c *twitg0.Client, groupID, maxID string) (*twitg0.Result[*GroupMessage], error) {
	data, last, err := dmMessages(ctx, c, groupID, maxID)
	if err != nil {
		return nil, err
	}
	messages := make([]*GroupMessage, len(data))
	for i, d := range data {
		messages[i] = newGroupMessage(c, d, jsonx.Str(d, "sender_id"), groupID)
	}
	return dmPage(messages, last, func(ctx context.Context, cur string) (*twitg0.Result[*GroupMessage], error) {
		return GetGroupHistory(ctx, c, groupID, cur)
	}), nil
}

// GetGroup fetches a group by id.
func GetGroup(ctx context.Context, c *twitg0.Client, groupID string) (*Group, error) {
	resp, err := dmConversation(ctx, c, groupID, "")
	if err != nil {
		return nil, err
	}
	return newGroup(c, groupID, jsonx.Map(resp)), nil
}

// AddGroupMembers adds users to a group. It succeeds on any 2xx answer, like
// the other DM mutations (see AddReaction), and an empty list is sent as it
// is.
func AddGroupMembers(ctx context.Context, c *twitg0.Client, groupID string, userIDs []string) error {
	// A nil slice would be sent as null.
	_, _, err := core.From(c).GQLPost(ctx, api.GQLAddParticipantsMutation,
		core.Vars{"addedParticipants": append([]string{}, userIDs...), "conversationId": groupID}, nil, nil)
	return err
}

// ChangeGroupName renames a group.
func ChangeGroupName(ctx context.Context, c *twitg0.Client, groupID, name string) error {
	_, _, err := core.From(c).Post(ctx, fmt.Sprintf(api.V11ConversationUpdateName, groupID),
		&core.Call{Header: core.From(c).FormHeaders(), Form: url.Values{"name": {name}}})
	return err
}
