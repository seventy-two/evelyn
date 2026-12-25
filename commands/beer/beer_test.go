package beer

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memStore map[string][]byte

func (s memStore) GetValue(key string, v interface{}) (bool, error) {
	b, ok := s[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, v)
}

func (s memStore) SetValue(key string, v interface{}) error {
	b, err := json.Marshal(v)
	s[key] = b
	return err
}

// discord is a fake Discord API. Every message sent gets the ID "card".
type discord struct{ requests, bodies []string }

func (d *discord) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		body = string(b)
	}
	d.requests = append(d.requests, req.Method+" "+strings.TrimPrefix(req.URL.Path, "/api/v9/channels/c/messages"))
	d.bodies = append(d.bodies, body)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: req,
		Body: io.NopCloser(strings.NewReader(`{"id":"card"}`))}, nil
}

func (d *discord) last() string { return d.bodies[len(d.bodies)-1] }

func setup(t *testing.T) (*discordgo.Session, *discord) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/info/") {
			score := map[string]string{"/info/7": "3.28582", "/info/8": "4.1"}[r.URL.Path]
			io.WriteString(w, `{"response":{"beer":{"rating_count":9,"rating_score":`+score+`}}}`)
			return
		}
		io.WriteString(w, `{"response":{"beers":{"items":[{"beer":{"bid":7,"beer_name":"Old Tom Ginger","beer_label":"http://x/l.png",
			"beer_abv":6,"beer_style":"Spiced / Herbed Beer","beer_description":"Long blurb","auth_rating":4},
			"brewery":{"brewery_name":"Robinsons Brewery","country_name":"England"}},
			{"beer":{"bid":8,"beer_name":"Ginger Tom","beer_style":"Bitter"},"brewery":{"brewery_name":"Brass Castle"}}]}}}`)
	}))
	t.Cleanup(api.Close)
	d := &discord{}
	s, _ := discordgo.New("Bot x")
	s.Client.Transport = d
	s.State.User = &discordgo.User{ID: "bot"}
	serviceConfig = &Service{TargetURL: api.URL + "/?q=%s&%s", InfoURL: api.URL + "/info/%d?%s"}
	ratings = newRatingBook(memStore{})
	return s, d
}

func message(user, content, replyTo string) *discordgo.MessageCreate {
	m := &discordgo.Message{ID: "m", ChannelID: "c", Content: content, Author: &discordgo.User{ID: user, Username: user}}
	if replyTo != "" {
		m.MessageReference = &discordgo.MessageReference{MessageID: replyTo, ChannelID: "c"}
	}
	return &discordgo.MessageCreate{Message: m}
}

func TestAskRateAndShow(t *testing.T) {
	s, d := setup(t)
	invokeCommand(s, message("megz", "!beer old tom", ""))
	assert.Contains(t, d.last(), "What do you rate it")
	assert.Contains(t, d.last(), "Untappd 66")
	assert.Contains(t, d.last(), "Long blurb")

	// Other people's numbers and ordinary chat aren't ratings.
	invokeCommand(s, message("slamm", "50", ""))
	invokeCommand(s, message("megz", "it's 5 quid", ""))
	invokeCommand(s, message("megz", "2026", ""))
	require.Len(t, d.requests, 1)

	invokeCommand(s, message("megz", "85", ""))
	require.Len(t, d.requests, 3)
	assert.Contains(t, d.requests[1], "PUT /m/reactions/")
	assert.Equal(t, "PATCH /card", d.requests[2])
	assert.Contains(t, d.last(), `"components":[]`)
	assert.Contains(t, d.last(), "Long blurb")
	assert.Contains(t, d.last(), "megz **85**")
	assert.NotContains(t, d.last(), "What do you rate it")

	// Only the first number counts.
	invokeCommand(s, message("megz", "12", ""))
	require.Len(t, d.requests, 3)

	// Someone else sees the rating and is asked for theirs.
	invokeCommand(s, message("slamm", "!beer old tom", ""))
	assert.Contains(t, d.last(), "megz **85**")
	assert.Contains(t, d.last(), "What do you rate it")

	// Asking again doesn't ask for a rating already given, and a stray number
	// doesn't replace it, but a reply to the card does.
	invokeCommand(s, message("megz", "!beer old tom", ""))
	assert.NotContains(t, d.last(), "What do you rate it")
	n := len(d.requests)
	invokeCommand(s, message("megz", "3", ""))
	assert.Len(t, d.requests, n)
	invokeCommand(s, message("megz", "90", "card"))
	assert.Contains(t, d.last(), "megz **90**")
}

func TestReplies(t *testing.T) {
	s, d := setup(t)
	now := time.Now()
	ratings.now = func() time.Time { return now }
	invokeCommand(s, message("megz", "!beer old tom", ""))
	now = now.Add(askWindow + time.Minute)

	invokeCommand(s, message("megz", "85", "")) // too late for a bare number
	invokeCommand(s, message("megz", "85", "other"))
	invokeCommand(s, message("slamm", "85", "card"))
	require.Len(t, d.requests, 1)
	assert.False(t, IsRating(message("slamm", "85", "card").Message))
	assert.False(t, IsRating(message("megz", "nice", "card").Message))

	assert.True(t, IsRating(message("megz", "101", "card").Message))
	invokeCommand(s, message("megz", "101", "card"))
	assert.Contains(t, d.last(), "0 to 100")

	invokeCommand(s, message("megz", "0", "card"))
	assert.Contains(t, d.last(), "megz **0**")
}

func TestParseScore(t *testing.T) {
	for in, want := range map[string]int{"0": 0, " 85 ": 85, "85%": 85, "85/100": 85, "150": 150} {
		got, ok := parseScore(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "-1", "7.5", "8/10", "85 ish", "12345"} {
		_, ok := parseScore(in)
		assert.False(t, ok, in)
	}
}

func TestEmbed(t *testing.T) {
	e := embed(beer{Name: "X", Style: "IPA", ABV: 5.5, Brewery: "B", Country: "Wales"},
		map[string]rating{"1": {Name: "a", Score: 60}, "2": {Name: "b", Score: 80}}, "3")
	assert.Equal(t, "IPA · 5.5%\nB, Wales\n🍺 b **80** · a **60**", e.Description)
	e = embed(beer{Style: "IPA", Brewery: "B", Desc: "Hoppy."}, map[string]rating{"1": {Name: "a", Score: 60}}, "1")
	assert.Equal(t, "IPA\nB\n\nHoppy.\n\n🍺 a **60**", e.Description)
	assert.Nil(t, e.Footer)
	e = embed(beer{Name: "X"}, nil, "3")
	assert.Nil(t, e.Thumbnail)
	assert.NotNil(t, e.Footer)
}

func choose(user, value string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		ID: "1", Token: "tok", Type: discordgo.InteractionMessageComponent, ChannelID: "c",
		Message: &discordgo.Message{ID: "card"}, Member: &discordgo.Member{User: &discordgo.User{ID: user}},
		Data: discordgo.MessageComponentInteractionData{CustomID: pickerID, Values: []string{value}},
	}}
}

func TestPick(t *testing.T) {
	s, d := setup(t)
	invokeCommand(s, message("megz", "!beer ginger tom", ""))
	assert.Contains(t, d.last(), `"label":"Ginger Tom","value":"8","description":"Brass Castle · Bitter"`)
	assert.NotContains(t, d.last(), `"value":"7"`)

	pick(s, choose("slamm", "8"))
	assert.Contains(t, d.last(), "Only the person")
	pick(s, choose("megz", "99"))
	assert.Contains(t, d.last(), "Couldn't find")

	pick(s, choose("megz", "8"))
	assert.Equal(t, "PATCH /card", d.requests[len(d.requests)-1])
	assert.Contains(t, d.last(), `"title":"Ginger Tom"`)
	assert.Contains(t, d.last(), "Untappd 82")
	assert.Contains(t, d.last(), `"value":"7"`)

	// The rating goes to the beer that was picked.
	invokeCommand(s, message("megz", "85", ""))
	given, _ := ratings.forBeer(8)
	assert.Equal(t, 85, given["megz"].Score)
	given, _ = ratings.forBeer(7)
	assert.Empty(t, given)
}

func TestErrorsHideTheKey(t *testing.T) {
	setup(t)
	serviceConfig.TargetURL = "http://127.0.0.1:1/?q=%s&%s"
	serviceConfig.APIKey = "sekrit"
	_, err := getBeers("x")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sekrit")
	assert.Zero(t, func() int { serviceConfig.InfoURL = "http://127.0.0.1:1/%d?%s"; return average(7) }())
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "é", truncate("é"))
	assert.Len(t, []rune(truncate(strings.Repeat("é", 200))), maxOptionLen)
}
