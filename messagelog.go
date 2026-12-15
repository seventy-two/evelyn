package main

import (
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"

	"github.com/seventy-two/evelyn/passive/slop"
)

// messageRecord is one line of the JSON message log, which discstats reads
// to build channel statistics.
type messageRecord struct {
	ID         string    `json:"id"`
	GuildID    string    `json:"guild_id,omitempty"`
	ChannelID  string    `json:"channel_id"`
	AuthorID   string    `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Bot        bool      `json:"bot,omitempty"`
	Type       int       `json:"type"`
	Timestamp  time.Time `json:"timestamp"`
	Content    string    `json:"content"`
	ReplyTo    string    `json:"reply_to,omitempty"`
	// Uploads (images, video, files) and stickers, counted: slopmaster
	// gives each the worth of a few words.
	Attachments int `json:"attachments,omitempty"`
	Stickers    int `json:"stickers,omitempty"`
	// VoiceSeconds is set on voice ticks (Type voiceTickType): how long the
	// author has just spent talking in ChannelID. See voicelog.go.
	VoiceSeconds int `json:"voice_seconds,omitempty"`
	// Slop marks Evelyn's own Slopmaster posts (news, Exchange listings):
	// she plays the game, but those must not count as her chat.
	Slop bool `json:"slop,omitempty"`
	// EmbedText is the text of the message's embeds (titles, descriptions,
	// fields), so a bot's card replies (slash commands mostly) can count in
	// slopmaster like chat.
	EmbedText string `json:"embed_text,omitempty"`
}

func newMessageRecord(m *discordgo.MessageCreate) messageRecord {
	r := messageRecord{
		ID:         m.ID,
		GuildID:    m.GuildID,
		ChannelID:  m.ChannelID,
		AuthorID:   m.Author.ID,
		AuthorName: m.Author.Username,
		Bot:        m.Author.Bot,
		Type:       int(m.Type),
		Timestamp:  m.Timestamp,
		Content:    m.Content,
	}
	if m.Author.GlobalName != "" {
		r.AuthorName = m.Author.GlobalName
	}
	if m.Member != nil && m.Member.Nick != "" {
		r.AuthorName = m.Member.Nick
	}
	if m.MessageReference != nil {
		r.ReplyTo = m.MessageReference.MessageID
	}
	r.Attachments = len(m.Attachments)
	r.Stickers = len(m.StickerItems)
	r.EmbedText = slop.EmbedText(m.Embeds)
	return r
}

// messageLog appends records to evelyn's JSON message log, one per line.
// Chat messages and voice ticks (see voicelog.go) share it.
type messageLog struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func openMessageLog(path string) *messageLog {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		log.Fatalf("opening message log: %v", err)
	}
	return &messageLog{enc: json.NewEncoder(f)}
}

func (l *messageLog) write(r messageRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.enc.Encode(r); err != nil {
		log.Errorf("writing message log: %v", err)
	}
}

// messageHandler appends each message received from Discord to the log.
func (l *messageLog) messageHandler() func(s *discordgo.Session, m *discordgo.MessageCreate) {
	return func(s *discordgo.Session, m *discordgo.MessageCreate) {
		if m.Author == nil {
			return
		}
		r := newMessageRecord(m)
		if s.State != nil && s.State.User != nil && m.Author.ID == s.State.User.ID {
			r.Slop = slop.WasSent(slop.SentKey(m.Content, m.Embeds), time.Now())
		}
		l.write(r)
	}
}
