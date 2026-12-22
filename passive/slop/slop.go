// Package slop posts Slopmaster's news to Discord: every raid kill, and
// any very rare drop (Mythic or better, Wikidle's tiers) or variant kill
// (Mega-, Mecha-, Nuclear-, Void-) from a player's own bosses. slopmaster decides which kills are worth a post; this just follows
// its list. Raid bosses' rages and knockouts are plain one-liners.
package slop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"
)

const (
	cursorKey = "slop:kills" // the last kill posted (a cursor)
	newsKey   = "slop:news"  // the last rage or knockout posted
	raidKey   = "slop:raid"  // the Discord message of the last raid kill
)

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

// Boss is a raid boss as slopmaster describes it.
type Boss struct {
	Name     string `json:"name"`
	HP       int64  `json:"hp"`
	WeakText string `json:"weak_text"`
	Blurb    string `json:"blurb"`
	Sprite   string `json:"sprite"` // a path on the game's site
	Channel  string `json:"channel"`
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
		Name       string `json:"name"`
		Item       string `json:"item"`
		Rarity     int    `json:"rarity"`
		RarityName string `json:"rarity_name"`
		Color      string `json:"color"` // #rrggbb
		Notable    bool   `json:"notable"`
	} `json:"drops"`
	Next *Boss `json:"next"` // raid kills: who's up now
	// Finisher landed a raid kill's killing blow; "" when it was a bot or
	// a player on autopilot (they aren't named in Discord).
	Finisher string `json:"finisher"`
	// Outcome is how a raid boss went: "killed" ("" from before there were
	// others), or "wounded" or "escaped" when it tired out and got away.
	Outcome string `json:"outcome"`
}

// fate says how a raid boss went, after its name.
func (k Kill) fate() string {
	switch k.Outcome {
	case "wounded":
		return " got away wounded"
	case "escaped":
		return " got away"
	}
	return " defeated"
}

type poster struct {
	config *Service
	client *http.Client
	send   func(*discordgo.MessageSend) error
	// post sends a raid kill and returns its message ID, and del deletes
	// one: each raid kill replaces the one before (17 Dec 2026, the user).
	// Without them a raid kill goes through send and nothing is deleted.
	post func(*discordgo.MessageSend) (string, error)
	del  func(id string) error
}

// noMentions lets a post ping nobody: an empty parse list, not a missing one.
func noMentions() *discordgo.MessageAllowedMentions {
	return &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
}

// everyoneRE finds @everyone and @here, which a boss's line can say
// (Nyx Unread's is "@everyone").
var everyoneRE = regexp.MustCompile(`@(everyone|here)`)

// defuse puts a zero-width space after the @ of @everyone and @here, so they
// show as plain text and never look like a ping (20 Dec 2026, the user:
// Evelyn should never @everyone).
func defuse(s string) string { return everyoneRE.ReplaceAllString(s, "@\u200b$1") }

// RegisterService starts following slopmaster's kills.
func RegisterService(dg *discordgo.Session, config *Service) {
	if config.URL == "" || config.ChannelID == "" {
		return
	}
	p := &poster{
		config: config,
		client: &http.Client{Timeout: 10 * time.Second},
		send: func(m *discordgo.MessageSend) error {
			m.AllowedMentions = noMentions()
			m.Content = defuse(m.Content)
			noteSent(SentKey(m.Content, m.Embeds), time.Now())
			_, err := dg.ChannelMessageSendComplex(config.ChannelID, m)
			return err
		},
	}
	p.post = func(m *discordgo.MessageSend) (string, error) {
		m.AllowedMentions = noMentions()
		m.Content = defuse(m.Content)
		noteSent(SentKey(m.Content, m.Embeds), time.Now())
		msg, err := dg.ChannelMessageSendComplex(config.ChannelID, m)
		if err != nil {
			return "", err
		}
		return msg.ID, nil
	}
	p.del = func(id string) error { return dg.ChannelMessageDelete(config.ChannelID, id) }
	go func() {
		for {
			if err := p.tick(); err != nil {
				log.Errorf("slop: %s", err)
			}
			if err := p.news(); err != nil {
				log.Errorf("slop news: %s", err)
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
		// A new game: say hello with the raid boss that's up, then follow
		// its kills from the start.
		if err := p.intro(); err != nil {
			return err // try again next time
		}
		cur = cursor{DB: db}
		if kills, _, err = p.fetch(0); err != nil {
			return err
		}
		if err := p.config.Store.SetValue(cursorKey, cur); err != nil {
			return err
		}
	}
	for _, k := range kills {
		if k.Kind == "raid" {
			// Two plain lines, no card (15 Dec 2026, the user).
			if err := p.postRaid(&discordgo.MessageSend{Content: raidText(k)}); err != nil {
				return err // try again next time
			}
		} else if err := p.send(&discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{embed(k)}}); err != nil {
			return err // try again next time
		}
		cur.After = k.ID
		if err := p.config.Store.SetValue(cursorKey, cur); err != nil {
			return err
		}
	}
	return nil
}

// postRaid posts a raid kill, then deletes the previous raid kill's
// message, so only the latest stays in the channel. A failed delete (say,
// a moderator already removed it) is logged and forgotten.
func (p *poster) postRaid(m *discordgo.MessageSend) error {
	if p.post == nil || p.del == nil {
		return p.send(m)
	}
	var prev string
	if _, err := p.config.Store.GetValue(raidKey, &prev); err != nil {
		return fmt.Errorf("loading last raid message: %w", err)
	}
	id, err := p.post(m)
	if err != nil {
		return err
	}
	if err := p.config.Store.SetValue(raidKey, id); err != nil {
		return err
	}
	if prev != "" && prev != id {
		if err := p.del(prev); err != nil {
			log.Errorf("slop: deleting raid message %s: %s", prev, err)
		}
	}
	return nil
}

// Event is a raid boss's rage or a knockout, already worded.
type Event struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

// news posts the rages and knockouts after the news cursor as one-liners,
// several at once in one message.
func (p *poster) news() error {
	var cur cursor
	if _, err := p.config.Store.GetValue(newsKey, &cur); err != nil {
		return fmt.Errorf("loading news cursor: %w", err)
	}
	var es []Event
	db, err := p.get(fmt.Sprintf("/news?after=%d", cur.After), &es)
	if err != nil {
		return err
	}
	if db != cur.DB { // a new game: from its start
		cur = cursor{DB: db}
		if _, err := p.get("/news?after=0", &es); err != nil {
			return err
		}
	}
	for len(es) > 0 {
		var lines []string
		n, size := 0, 0
		for ; n < len(es) && size+len(es[n].Text)+1 <= 2000; n++ {
			lines = append(lines, es[n].Text)
			size += len(es[n].Text) + 1
		}
		if n == 0 { // one too long for a message: shouldn't happen
			n, lines = 1, []string{es[0].Text[:1990]}
		}
		if err := p.send(&discordgo.MessageSend{Content: strings.Join(lines, "\n")}); err != nil {
			return err // try again next time
		}
		cur.After = es[n-1].ID
		es = es[n:]
		if err := p.config.Store.SetValue(newsKey, cur); err != nil {
			return err
		}
	}
	return p.config.Store.SetValue(newsKey, cur)
}

// get reads JSON from slopmaster's internal API, and the database's ID.
func (p *poster) get(path string, v any) (string, error) {
	resp, err := p.client.Get(strings.TrimSuffix(p.config.URL, "/") + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", path, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return resp.Header.Get("X-Slop-DB"), nil
}

// intro posts the launch message: what the game is, /slop, and the raid boss.
func (p *poster) intro() error {
	resp, err := p.client.Get(strings.TrimSuffix(p.config.URL, "/") + "/raid")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("raid: %s", resp.Status)
	}
	var b Boss
	if err := json.NewDecoder(resp.Body).Decode(&b); err != nil {
		return fmt.Errorf("raid: %w", err)
	}
	return p.send(&discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{introEmbed(b)}})
}

func introEmbed(b Boss) *discordgo.MessageEmbed {
	channel := b.Channel
	if channel == "" {
		channel = "this channel"
	}
	e := &discordgo.MessageEmbed{
		Title: "Slopmaster is live",
		URL:   PublicURL,
		Color: 0xe5564d,
		Description: fmt.Sprintf("Every message you send in %s hits the raid boss, and your own boss, for its length in characters. "+
			"Bosses drop loot: magic weapons (some cursed), Weapons of Power, power-ups, chests and very rare pets.\n\n"+
			"Type **/slop** to get your own page.", channel),
		Fields: []*discordgo.MessageEmbedField{bossField("Raid boss up now", b)},
	}
	if t := thumb(b); t != nil {
		e.Thumbnail = t
	}
	return e
}

// bossField describes a boss: name, blurb, hit points and weakness.
func bossField(title string, b Boss) *discordgo.MessageEmbedField {
	lines := []string{"**" + b.Name + "**"}
	if b.Blurb != "" {
		lines = append(lines, "*"+b.Blurb+"*")
	}
	weak := b.WeakText
	if weak == "" {
		weak = "No weakness"
	}
	lines = append(lines, fmt.Sprintf("%s HP · %s", commas(b.HP), weak))
	return &discordgo.MessageEmbedField{Name: title, Value: strings.Join(lines, "\n")}
}

func thumb(b Boss) *discordgo.MessageEmbedThumbnail {
	if b.Sprite == "" {
		return nil
	}
	return &discordgo.MessageEmbedThumbnail{URL: PublicURL + b.Sprite}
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

// embed is the post for a kill. A raid kill lists the top damage and any
// very rare drops; a ladder kill is a very rare find. The embed takes the
// rarest drop's colour.
func embed(k Kill) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{URL: PublicURL, Color: 0xe5564d}
	best := -1
	var drops []string
	for _, d := range k.Drops {
		if !d.Notable {
			continue
		}
		drops = append(drops, fmt.Sprintf("%s: **%s**", d.Name, d.Item))
		if d.Rarity > best {
			best = d.Rarity
			if c, err := strconv.ParseInt(strings.TrimPrefix(d.Color, "#"), 16, 32); err == nil {
				e.Color = int(c)
			}
		}
	}
	if k.Kind == "raid" {
		e.Title = k.Boss + k.fate()
		var top []string
		for i, t := range k.Top {
			top = append(top, fmt.Sprintf("%d. %s: %s", i+1, t.Name, commas(t.Dmg)))
		}
		e.Description = strings.Join(top, "\n")
		e.Footer = &discordgo.MessageEmbedFooter{Text: "Loot for everyone who hit it. /slop to see yours"}
		if len(drops) > 0 {
			e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "Very rare drops", Value: strings.Join(drops, "\n")})
		}
		// One post per raid kill: who died, and who's up next.
		if k.Next != nil {
			e.Fields = append(e.Fields, bossField("Next up", *k.Next))
			e.Thumbnail = thumb(*k.Next)
		}
		return e
	}
	var finds []string
	for _, d := range k.Drops {
		if d.Notable {
			finds = append(finds, article(d.Item))
		}
	}
	// A variant kill ("Mecha-Bush") is news by itself; a very rare find too.
	variant := strings.Contains(k.Boss, "-")
	switch {
	case len(finds) == 0:
		e.Title = fmt.Sprintf("%s beat %s", k.User, k.Boss)
	case variant:
		e.Title = fmt.Sprintf("%s beat %s and found %s", k.User, k.Boss, strings.Join(finds, " and "))
	default:
		e.Title = fmt.Sprintf("%s found %s", k.User, strings.Join(finds, " and "))
		e.Description = "Dropped by " + k.Boss
	}
	e.Footer = &discordgo.MessageEmbedFooter{Text: "/slop to see your own boss and loot"}
	return e
}

// raidText is a raid kill as two plain lines: who died and the very rare
// drops, then who's up next.
//
//	Mao defeated, Evelyn received Mythic Flak Cannon
//	Finished by dk
//	Next up, Chinggis Khan 71,000,000/71,000,000
func raidText(k Kill) string {
	text := k.Boss + k.fate()
	var drops []string
	for _, d := range k.Drops {
		if d.Notable {
			drops = append(drops, d.Name+" received "+d.Item)
		}
	}
	if len(drops) > 0 {
		text += ", " + strings.Join(drops, ", ")
	}
	if k.Finisher != "" {
		by := "Finished by "
		if k.fate() != " defeated" {
			by = "Last hit by " // nobody finished it
		}
		text += "\n" + by + k.Finisher
	}
	if k.Next != nil {
		text += fmt.Sprintf("\nNext up, %s %s/%s", k.Next.Name, commas(k.Next.HP), commas(k.Next.HP))
	}
	return text
}

// article puts "a" or "an" before a name: "a Mythic weapon", "an Ancient
// trinket". A pet's name is someone's ("Bush's WMD"), so it gets none.
func article(s string) string {
	if strings.Contains(s, "'s ") {
		return s
	}
	if s != "" && strings.ContainsRune("AEIOUaeiou", rune(s[0])) {
		return "an " + s
	}
	return "a " + s
}

func commas(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
