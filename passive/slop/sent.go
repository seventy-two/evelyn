package slop

import (
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// SentKey is what identifies a post: its text and its embeds' titles (an
// embed-only post has no text).
func SentKey(content string, embeds []*discordgo.MessageEmbed) string {
	var titles []string
	for _, e := range embeds {
		if e != nil {
			titles = append(titles, e.Title)
		}
	}
	if content == "" && strings.Join(titles, "") == "" {
		return ""
	}
	return content + "\x00" + strings.Join(titles, "\x00")
}

// EmbedText is the readable text of a message's embeds: titles,
// descriptions and fields, one per line.
func EmbedText(embeds []*discordgo.MessageEmbed) string {
	var parts []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	for _, e := range embeds {
		if e == nil {
			continue
		}
		add(e.Title)
		add(e.Description)
		for _, f := range e.Fields {
			if f != nil {
				add(f.Name)
				add(f.Value)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// sent remembers the text of each post the poster is about to send, so the
// message log can mark Evelyn's own Slopmaster posts: Evelyn plays
// Slopmaster herself, and her news posts must not hit the bosses they
// report on. A post is noted before it's sent (Discord's echo of it can
// arrive before the send returns) and forgotten after sentTTL.
var sent = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

const sentTTL = 10 * time.Minute

func noteSent(content string, now time.Time) {
	if content == "" {
		return
	}
	sent.Lock()
	defer sent.Unlock()
	for c, at := range sent.at {
		if now.Sub(at) > sentTTL {
			delete(sent.at, c)
		}
	}
	sent.at[content] = now
}

// WasSent says whether content is the text of a post the poster sent in the
// last sentTTL, and forgets it (each post is logged once).
func WasSent(content string, now time.Time) bool {
	if content == "" {
		return false
	}
	sent.Lock()
	defer sent.Unlock()
	at, ok := sent.at[content]
	if !ok || now.Sub(at) > sentTTL {
		return false
	}
	delete(sent.at, content)
	return true
}
