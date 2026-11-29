// Package spaces works with X Spaces: lookup and search, the audio stream
// URL, chat (history, and live listen and send over WebSocket), creating,
// scheduling and ending Spaces, and moderation.
//
//	sp := spaces.New(client)
//	space, err := sp.GetSpace(ctx, "1DXGydznBYWKM")
//	chat, err := sp.Chat(ctx, space)
//	defer chat.Close()
//	for msg, err := range chat.Listen(ctx) { ... }
package spaces
