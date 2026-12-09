// Package slop posts Slopmaster's boss kills to Discord: every raid kill,
// and players' milestone ladder kills and big drops. slopmaster decides
// which kills are worth a post; this just follows its list.
package slop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"
)

const cursorKey = "slop:kills" // the last kill posted (a cursor)

// cursor is the last kill posted from one slopmaster database. A reset
// database has a new ID, and the cursor starts again from 0.
type cursor struct {
	DB    string `json:"db"`
	After int64  `json:"after"`
}

// PublicURL is where people play.
const PublicURL = "https://slop.0x48.io"

// Service is the config: slopmaster's internal API (SLOPMASTER_INTERNAL_URL,
// local), the channel to post in, and how often to check.
type Service struct {
	URL       string
	ChannelID string
	Interval  time.Duration
	Store     Store
}

// Store keeps the cursor (evelyn's Badger DB).
type Store interface {
	GetValue(key string, v interface{}) (bool, error)
	SetValue(key string, v interface{}) error
}

// Kill is one of slopmaster's announced kills.
type Kill struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"` // raid or ladder
	Boss string `json:"boss"`
	User string `json:"user"`
	Top  []struct {
		Name string `json:"name"`
		Dmg  int64  `json:"dmg"`
	} `json:"top"`
	Drops []struct {
		Name   string `json:"name"`
		Item   string `json:"item"`
		Rarity int    `json:"rarity"`
		Slot   string `json:"slot"`
	} `json:"drops"`
}

type poster struct {
	config *Service
	client *http.Client
	send   func(*discordgo.MessageSend) error
}

// RegisterService starts following slopmaster's kills.
func RegisterService(dg *discordgo.Session, config *Service) {
	if config.URL == "" || config.ChannelID == "" {
		return
	}
	p := &poster{
		config: config,
		client: &http.Client{Timeout: 10 * time.Second},
		send: func(m *discordgo.MessageSend) error {
			m.AllowedMentions = &discordgo.MessageAllowedMentions{}
			_, err := dg.ChannelMessageSendComplex(config.ChannelID, m)
			return err
		},
	}
	go func() {
		for {
			if err := p.tick(); err != nil {
				log.Errorf("slop: %s", err)
			}
			time.Sleep(config.Interval)
		}
	}()
}

// tick posts each kill after the cursor, moving the cursor after each post.
func (p *poster) tick() error {
	var cur cursor
	if _, err := p.config.Store.GetValue(cursorKey, &cur); err != nil {
		return fmt.Errorf("loading cursor: %w", err)
	}
	kills, db, err := p.fetch(cur.After)
	if err != nil {
		return err
	}
	if db != cur.DB {
		// A new database: its kills start again from 1.
		cur = cursor{DB: db}
		if kills, _, err = p.fetch(0); err != nil {
			return err
		}
		if err := p.config.Store.SetValue(cursorKey, cur); err != nil {
			return err
		}
	}
	for _, k := range kills {
		if err := p.send(&discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{embed(k)}}); err != nil {
			return err // try again next time
		}
		cur.After = k.ID
		if err := p.config.Store.SetValue(cursorKey, cur); err != nil {
			return err
		}
	}
	return nil
}

// fetch gets the kills after a kill ID, and the database's ID.
func (p *poster) fetch(after int64) ([]Kill, string, error) {
	resp, err := p.client.Get(fmt.Sprintf("%s/kills?after=%d", strings.TrimSuffix(p.config.URL, "/"), after))
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("kills: %s", resp.Status)
	}
	var kills []Kill
	if err := json.NewDecoder(resp.Body).Decode(&kills); err != nil {
		return nil, "", fmt.Errorf("kills: %w", err)
	}
	return kills, resp.Header.Get("X-Slop-DB"), nil
}

var rarityNames = []string{"Common", "Uncommon", "Rare", "Epic", "Legendary"}

// rarityColours match the page's rarity colours (dark theme).
var rarityColours = []int{0xa19dad, 0x5fcf6c, 0x64a6ff, 0xc08bff, 0xffa23f}

// embed is the post for a kill. A raid kill lists the top damage and the
// notable drops (Rare or better, and pets); a ladder kill names the player.
func embed(k Kill) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{URL: PublicURL, Color: 0xe5564d}
	best := -1
	var drops []string
	for _, d := range k.Drops {
		if d.Rarity >= 2 || d.Slot == "pet" || k.Kind == "ladder" {
			drops = append(drops, fmt.Sprintf("%s: **%s**", d.Name, d.Item))
		}
		best = max(best, d.Rarity)
	}
	if k.Kind == "raid" {
		e.Title = k.Boss + " defeated"
		var top []string
		for i, t := range k.Top {
			top = append(top, fmt.Sprintf("%d. %s: %s", i+1, t.Name, commas(t.Dmg)))
		}
		e.Description = strings.Join(top, "\n")
		e.Footer = &discordgo.MessageEmbedFooter{Text: "Loot for everyone who hit it. /slop to see yours"}
	} else {
		e.Title = fmt.Sprintf("%s beat %s", k.User, k.Boss)
		e.Footer = &discordgo.MessageEmbedFooter{Text: "/slop to see your own boss"}
	}
	if len(drops) > 0 {
		if len(drops) > 10 {
			drops = append(drops[:10], fmt.Sprintf("and %d more", len(drops)-10))
		}
		e.Fields = []*discordgo.MessageEmbedField{{Name: "Drops", Value: strings.Join(drops, "\n")}}
	}
	if best >= 2 && best < len(rarityColours) {
		e.Color = rarityColours[best]
	}
	return e
}

func commas(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
