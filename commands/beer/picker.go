package beer

import (
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"
)

// pickerID is the custom ID of the menu that changes a card's beer.
const pickerID = "beer:pick"

// maxOptionLen is Discord's limit on a menu option's label and description.
const maxOptionLen = 100

// picker is a menu of the card's other matches, or nothing if there are none.
func picker(c card) []discordgo.MessageComponent {
	var options []discordgo.SelectMenuOption
	for _, b := range c.Matches {
		if b.ID == c.Beer.ID || b.Name == "" {
			continue
		}
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate(b.Name),
			Description: truncate(strings.Trim(b.Brewery+" · "+b.Style, " ·")),
			Value:       strconv.Itoa(b.ID),
		})
	}
	if len(options) == 0 {
		return nil
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{
			MenuType:    discordgo.StringSelectMenu,
			CustomID:    pickerID,
			Placeholder: "Not this one?",
			Options:     options,
		},
	}}}
}

// pick switches a card to the beer chosen from its menu.
func pick(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Type != discordgo.InteractionMessageComponent || i.Message == nil {
		return
	}
	data := i.MessageComponentData()
	if data.CustomID != pickerID || len(data.Values) == 0 {
		return
	}
	user := i.User
	if i.Member != nil {
		user = i.Member.User
	}

	c, found := ratings.card(i.Message.ID)
	if !found {
		refuse(s, i, "That card's too old, look it up again.")
		return
	}
	if user == nil || user.ID != c.UserID {
		refuse(s, i, "Only the person who looked it up can change it.")
		return
	}
	b, ok := chosen(c.Matches, data.Values[0])
	if !ok {
		refuse(s, i, "Couldn't find that one, look it up again.")
		return
	}

	// Discord wants an answer within 3 seconds, and the average is another
	// request, so acknowledge first and edit the card after.
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	})
	if err != nil {
		log.Errorf("beer: acknowledging pick: %s", err)
	}

	b.Average = average(b.ID)
	c.Beer = b
	given, err := ratings.forBeer(b.ID)
	if err != nil {
		log.Errorf("beer: reading ratings: %s", err)
	}
	_, rated := given[c.UserID]
	if err := ratings.ask(i.Message.ID, i.ChannelID, c, !rated); err != nil {
		// Leave the card as it was, so it never shows one beer while
		// ratings go to another.
		log.Errorf("beer: saving card: %s", err)
		return
	}
	redraw(s, i.ChannelID, i.Message.ID, c, given, picker(c))
}

func chosen(matches []beer, id string) (beer, bool) {
	for _, b := range matches {
		if strconv.Itoa(b.ID) == id {
			return b, true
		}
	}
	return beer{}, false
}

// refuse answers a menu choice with a message only its user sees.
func refuse(s *discordgo.Session, i *discordgo.InteractionCreate, text string) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		log.Errorf("beer: answering pick: %s", err)
	}
}

func truncate(s string) string {
	if r := []rune(s); len(r) > maxOptionLen {
		return string(r[:maxOptionLen-1]) + "…"
	}
	return s
}
