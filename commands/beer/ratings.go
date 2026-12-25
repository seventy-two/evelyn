package beer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"
)

const (
	maxScore = 100

	// askWindow is how long a bare number in the channel counts as an answer.
	// Replying to the card works at any time.
	askWindow = 15 * time.Minute
)

// Store keeps values by key; database.Database implements it.
type Store interface {
	GetValue(key string, v interface{}) (bool, error)
	SetValue(key string, v interface{}) error
}

// rating is one person's score for a beer, with their name when they gave it.
type rating struct {
	Name  string    `json:"name"`
	Score int       `json:"score"`
	At    time.Time `json:"at"`
}

// card is a posted beer card and who asked for it.
type card struct {
	UserID string `json:"user_id"`
	Beer   beer   `json:"beer"`
	// Matches are the search results the card can switch between.
	Matches []beer `json:"matches,omitempty"`
}

type question struct {
	cardID string
	card   card
	asked  time.Time
}

// ratingBook stores ratings and tracks which questions are waiting for an
// answer.
type ratingBook struct {
	store Store
	now   func() time.Time

	mu      sync.Mutex
	waiting map[string]question // by channel and user
}

func newRatingBook(store Store) *ratingBook {
	return &ratingBook{store: store, now: time.Now, waiting: map[string]question{}}
}

func ratingsKey(beerID int) string    { return fmt.Sprintf("beer:ratings:%d", beerID) }
func cardKey(messageID string) string { return "beer:card:" + messageID }

// forBeer returns a beer's ratings by user ID.
func (r *ratingBook) forBeer(beerID int) (map[string]rating, error) {
	given := map[string]rating{}
	_, err := r.store.GetValue(ratingsKey(beerID), &given)
	return given, err
}

// ask records a card that was posted or switched to another beer. With wait set, the user's next bare number in the
// channel answers it too; otherwise only a reply to the card does, so that a
// stray number can't replace a rating they've already given.
func (r *ratingBook) ask(messageID, channelID string, c card, wait bool) error {
	r.mu.Lock()
	key := channelID + ":" + c.UserID
	delete(r.waiting, key)
	if wait {
		r.waiting[key] = question{cardID: messageID, card: c, asked: r.now()}
	}
	r.mu.Unlock()
	return r.store.SetValue(cardKey(messageID), c)
}

// match finds the card m answers, if any, and the score it gives. The score is
// only over maxScore for a reply to a card. A bare number answers a question
// once.
func (r *ratingBook) match(m *discordgo.Message) (string, card, int, bool) {
	score, ok := parseScore(m.Content)
	if !ok {
		return "", card{}, 0, false
	}
	key := m.ChannelID + ":" + m.Author.ID
	if m.MessageReference != nil {
		id := m.MessageReference.MessageID
		c, ok := r.repliedCard(m)
		if ok && score <= maxScore {
			r.mu.Lock()
			if r.waiting[key].cardID == id {
				delete(r.waiting, key)
			}
			r.mu.Unlock()
		}
		return id, c, score, ok
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	q, ok := r.waiting[key]
	if !ok || score > maxScore {
		return "", card{}, 0, false
	}
	delete(r.waiting, key)
	if r.now().Sub(q.asked) > askWindow {
		return "", card{}, 0, false
	}
	return q.cardID, q.card, score, true
}

// repliedCard returns the card m replies to, if m's author asked for it.
func (r *ratingBook) repliedCard(m *discordgo.Message) (card, bool) {
	c, found := r.card(m.MessageReference.MessageID)
	return c, found && c.UserID == m.Author.ID
}

// card returns the card posted as messageID.
func (r *ratingBook) card(messageID string) (card, bool) {
	var c card
	found, err := r.store.GetValue(cardKey(messageID), &c)
	if err != nil {
		log.Errorf("beer: reading card: %s", err)
		return card{}, false
	}
	return c, found
}

// save stores a score from the person who asked for c and returns all of the
// beer's ratings.
func (r *ratingBook) save(c card, name string, score int) (map[string]rating, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	given, err := r.forBeer(c.Beer.ID)
	if err != nil {
		return nil, err
	}
	given[c.UserID] = rating{Name: name, Score: score, At: r.now()}
	return given, r.store.SetValue(ratingsKey(c.Beer.ID), given)
}

// IsRating reports whether m is a number sent in reply to a beer card its
// author asked for. Replying mentions the bot, so the AI chat uses this to
// leave those messages alone.
func IsRating(m *discordgo.Message) bool {
	if ratings == nil || m.MessageReference == nil {
		return false
	}
	if _, ok := parseScore(m.Content); !ok {
		return false
	}
	_, ok := ratings.repliedCard(m)
	return ok
}

var scorePattern = regexp.MustCompile(`^(\d{1,4})\s*(?:%|/\s*100)?$`)

// parseScore reads a message that is only a whole number, optionally written
// as "85%" or "85/100".
func parseScore(s string) (int, bool) {
	m := scorePattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// ratingLine lists ratings from highest to lowest.
func ratingLine(given map[string]rating) string {
	list := make([]rating, 0, len(given))
	for _, r := range given {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Score != list[j].Score {
			return list[i].Score > list[j].Score
		}
		return list[i].Name < list[j].Name
	})
	parts := make([]string, len(list))
	for i, r := range list {
		parts[i] = fmt.Sprintf("%s **%d**", r.Name, r.Score)
	}
	return strings.Join(parts, " · ")
}
