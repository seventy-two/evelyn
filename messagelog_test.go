package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewMessageRecord(t *testing.T) {
	ts := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "3", GuildID: "g", ChannelID: "c", Content: "hello <@5>", Timestamp: ts, Type: discordgo.MessageTypeReply,
		Author:           &discordgo.User{ID: "1", Username: "seventytwo", GlobalName: "SeventyTwo"},
		Member:           &discordgo.Member{Nick: "72"},
		MessageReference: &discordgo.MessageReference{MessageID: "2"},
	}}
	b, err := json.Marshal(newMessageRecord(m))
	assert.NoError(t, err)
	assert.JSONEq(t, `{"id":"3","guild_id":"g","channel_id":"c","author_id":"1","author_name":"72","type":19,"timestamp":"2026-10-10T12:00:00Z","content":"hello <@5>","reply_to":"2"}`, string(b))

	m.Attachments = []*discordgo.MessageAttachment{{ID: "a"}, {ID: "b"}}
	m.StickerItems = []*discordgo.StickerItem{{ID: "s"}}
	r := newMessageRecord(m)
	assert.Equal(t, 2, r.Attachments)
	assert.Equal(t, 1, r.Stickers)

	m.Member = nil
	assert.Equal(t, "SeventyTwo", newMessageRecord(m).AuthorName, "global name when there's no nickname")
	m.Author.GlobalName = ""
	assert.Equal(t, "seventytwo", newMessageRecord(m).AuthorName)
}

func TestVoiceTicks(t *testing.T) {
	st := discordgo.NewState()
	g := &discordgo.Guild{ID: "g1", AfkChannelID: "afk", Members: []*discordgo.Member{
		{User: &discordgo.User{ID: "a", Username: "a_user", GlobalName: "Ay"}},
		{User: &discordgo.User{ID: "b", Username: "b_user"}, Nick: "Bee"},
		{User: &discordgo.User{ID: "c", Username: "c_user"}},
		{User: &discordgo.User{ID: "bot", Username: "bot", Bot: true}},
		{User: &discordgo.User{ID: "d", Username: "d_user"}},
		{User: &discordgo.User{ID: "e", Username: "e_user"}},
		{User: &discordgo.User{ID: "f", Username: "f_user"}},
	}, VoiceStates: []*discordgo.VoiceState{
		{UserID: "a", ChannelID: "v1"},
		{UserID: "b", ChannelID: "v1"},
		{UserID: "c", ChannelID: "v1", SelfMute: true}, // muted: no tick
		{UserID: "bot", ChannelID: "v2"},
		{UserID: "d", ChannelID: "v2"}, // alone but for a bot
		{UserID: "e", ChannelID: "afk"},
		{UserID: "f", ChannelID: "afk"},
	}}
	require.NoError(t, st.GuildAdd(g))

	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	ticks := voiceTicks(st, now, 60)
	require.Len(t, ticks, 2)
	names := map[string]string{}
	for _, r := range ticks {
		names[r.AuthorID] = r.AuthorName
		assert.Equal(t, voiceTickType, r.Type)
		assert.Equal(t, 60, r.VoiceSeconds)
		assert.Equal(t, "v1", r.ChannelID)
		assert.Equal(t, "g1", r.GuildID)
		assert.Equal(t, now, r.Timestamp)
	}
	assert.Equal(t, map[string]string{"a": "Ay", "b": "Bee"}, names)
	assert.NotEqual(t, ticks[0].ID, ticks[1].ID)

	assert.Empty(t, voiceTicks(st, now, 0))
}
