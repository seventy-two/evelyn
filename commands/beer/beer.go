// Package beer looks beers up on Untappd and keeps the ratings people give
// them.
package beer

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/seventy-two/Cara/web"
	log "github.com/sirupsen/logrus"
)

// Service configures the beer command.
type Service struct {
	APIKey    string
	TargetURL string
	Store     Store
}

var (
	serviceConfig *Service
	ratings       *ratingBook
)

type beerItem struct {
	Beer struct {
		Bid             int     `json:"bid"`
		BeerName        string  `json:"beer_name"`
		BeerLabel       string  `json:"beer_label"`
		BeerAbv         float64 `json:"beer_abv"`
		BeerStyle       string  `json:"beer_style"`
		BeerDescription string  `json:"beer_description"`
	} `json:"beer"`
	Brewery struct {
		BreweryName string `json:"brewery_name"`
		CountryName string `json:"country_name"`
	} `json:"brewery"`
}

type beerResult struct {
	Response struct {
		Beers struct {
			Items []beerItem `json:"items"`
		} `json:"beers"`
		Homebrew struct {
			Items []beerItem `json:"items"`
		} `json:"homebrew"`
	} `json:"response"`
}

// beer is what a card shows. It is stored with each card so that the card can
// be redrawn when it's rated.
type beer struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Label   string  `json:"label"`
	ABV     float64 `json:"abv"`
	Style   string  `json:"style"`
	Brewery string  `json:"brewery"`
	Country string  `json:"country"`
	Desc    string  `json:"desc"`
}

func getBeers(query string) ([]beer, error) {
	results := &beerResult{}
	err := web.GetJSON(fmt.Sprintf(serviceConfig.TargetURL, url.QueryEscape(query), serviceConfig.APIKey), results)
	if err != nil {
		return nil, err
	}
	var beers []beer
	for _, b := range append(results.Response.Beers.Items, results.Response.Homebrew.Items...) {
		beers = append(beers, beer{
			ID:      b.Beer.Bid,
			Name:    b.Beer.BeerName,
			Label:   b.Beer.BeerLabel,
			ABV:     b.Beer.BeerAbv,
			Style:   b.Beer.BeerStyle,
			Brewery: b.Brewery.BreweryName,
			Country: b.Brewery.CountryName,
			Desc:    strings.TrimSpace(b.Beer.BeerDescription),
		})
	}
	return beers, nil
}

// RegisterService registers the beer service
func RegisterService(dg *discordgo.Session, config *Service) {
	serviceConfig = config
	ratings = newRatingBook(config.Store)
	dg.AddHandler(invokeCommand)
}

func invokeCommand(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Author.ID == s.State.User.ID {
		return
	}
	matches := strings.Split(m.Content, " ")
	if matches[0] != "!beer" {
		rate(s, m)
		return
	}

	beers, err := getBeers(strings.Join(matches[1:], "+"))
	if err != nil {
		str := fmt.Sprintf("an error occured (%s)", err)
		fmtstr := fmt.Sprintf("```%s```", str)
		s.ChannelMessageSend(m.ChannelID, fmtstr)
		return
	}
	if len(beers) == 0 {
		s.ChannelMessageSend(m.ChannelID, "No beers :(")
		return
	}

	b := beers[0]
	given, err := ratings.forBeer(b.ID)
	if err != nil {
		log.Errorf("beer: reading ratings: %s", err)
	}
	msg, err := s.ChannelMessageSendEmbed(m.ChannelID, embed(b, given, m.Author.ID))
	if err != nil {
		log.Errorf("beer: sending card: %s", err)
		return
	}
	_, rated := given[m.Author.ID]
	if err := ratings.ask(msg.ID, m.ChannelID, m.Author.ID, b, !rated); err != nil {
		log.Errorf("beer: saving card: %s", err)
	}
}

// rate logs m as a rating if it answers a card its author asked for.
func rate(s *discordgo.Session, m *discordgo.MessageCreate) {
	cardID, c, score, ok := ratings.match(m.Message)
	if !ok {
		return
	}
	if score > maxScore {
		s.ChannelMessageSend(m.ChannelID, "Ratings go from 0 to 100.")
		return
	}
	given, err := ratings.save(c, displayName(m), score)
	if err != nil {
		log.Errorf("beer: saving rating: %s", err)
		s.ChannelMessageSend(m.ChannelID, "Couldn't save that rating.")
		return
	}
	if err := s.MessageReactionAdd(m.ChannelID, m.ID, "🍺"); err != nil {
		log.Errorf("beer: reacting: %s", err)
	}
	if _, err := s.ChannelMessageEditEmbed(m.ChannelID, cardID, embed(c.Beer, given, c.UserID)); err != nil {
		log.Errorf("beer: updating card: %s", err)
	}
}

// embed draws a beer's card: its details and description, everyone's ratings, and a
// question for the person who asked if they haven't rated it.
func embed(b beer, given map[string]rating, askerID string) *discordgo.MessageEmbed {
	var details []string
	if b.Style != "" {
		details = append(details, b.Style)
	}
	if b.ABV > 0 {
		details = append(details, strconv.FormatFloat(b.ABV, 'f', -1, 64)+"%")
	}
	brewery := b.Brewery
	if b.Country != "" {
		brewery = strings.TrimPrefix(brewery+", "+b.Country, ", ")
	}
	lines := []string{strings.Join(details, " · "), brewery}
	if b.Desc != "" {
		lines = append(lines, "", b.Desc)
	}
	if len(given) > 0 {
		if b.Desc != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "🍺 "+ratingLine(given))
	}

	e := &discordgo.MessageEmbed{Title: b.Name, Description: strings.TrimSpace(strings.Join(lines, "\n"))}
	if b.Label != "" {
		e.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: b.Label}
	}
	if _, rated := given[askerID]; !rated {
		e.Footer = &discordgo.MessageEmbedFooter{Text: "What do you rate it, 0-100?"}
	}
	return e
}

func displayName(m *discordgo.MessageCreate) string {
	switch {
	case m.Member != nil && m.Member.Nick != "":
		return m.Member.Nick
	case m.Author.GlobalName != "":
		return m.Author.GlobalName
	}
	return m.Author.Username
}
