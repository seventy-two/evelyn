package slop

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStore map[string][]byte

func (f fakeStore) GetValue(key string, v interface{}) (bool, error) {
	b, ok := f[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, v)
}

func (f fakeStore) SetValue(key string, v interface{}) error {
	b, err := json.Marshal(v)
	f[key] = b
	return err
}

const kills = `[
 {"id":3,"kind":"raid","boss":"Raid boss 1","top":[{"name":"Megz","dmg":2100},{"name":"dk","dmg":900}],
  "drops":[{"name":"Megz","item":"Mythic trinket","rarity":6,"rarity_name":"Mythic","color":"#e65a5a","notable":true},
           {"name":"dk","item":"Common weapon","rarity":1,"rarity_name":"Common","color":"#d8e4ff"}],
  "next":{"name":"Tony Blair","hp":4200,"weak_text":"Weak to replies","blurb":"Forty-five minutes","sprite":"/bosses/blair.png"}},
 {"id":5,"kind":"ladder","boss":"Boss 5","user":"dk","top":[{"name":"dk","dmg":3200}],
  "drops":[{"name":"dk","item":"Ancient armour","rarity":7,"rarity_name":"Ancient","color":"#46c7c7","notable":true}]}
]`

const raidNow = `{"name":"Thatcher","hp":3000,"weak_text":"Weak to long messages","blurb":"Milk snatcher","sprite":"/bosses/thatcher.png","channel":"#idiots"}`

func TestTickPostsAfterCursor(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Slop-DB", "db1")
		if r.URL.Path == "/raid" {
			w.Write([]byte(raidNow))
			return
		}
		asked = append(asked, r.URL.String())
		if r.URL.Query().Get("after") == "0" {
			w.Write([]byte(kills))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	store := fakeStore{}
	var sent []*discordgo.MessageSend
	p := &poster{config: &Service{URL: srv.URL, Store: store}, client: srv.Client(),
		send: func(m *discordgo.MessageSend) error { sent = append(sent, m); return nil }}

	require.NoError(t, p.tick())
	require.Len(t, sent, 3, "the intro, then the two kills")
	intro := sent[0].Embeds[0]
	assert.Equal(t, "Slopmaster is live", intro.Title)
	assert.Contains(t, intro.Description, "in #idiots")
	assert.Contains(t, intro.Description, "/slop")
	assert.Contains(t, intro.Fields[0].Value, "**Thatcher**")
	assert.Contains(t, intro.Fields[0].Value, "3,000 HP · Weak to long messages")
	assert.Equal(t, PublicURL+"/bosses/thatcher.png", intro.Thumbnail.URL)
	sent = sent[1:]
	raid := sent[0].Embeds[0]
	assert.Equal(t, "Raid boss 1 defeated", raid.Title)
	assert.Equal(t, "1. Megz: 2,100\n2. dk: 900", raid.Description)
	assert.Equal(t, "Megz: **Mythic trinket**", raid.Fields[0].Value, "only very rare drops are listed")
	require.Len(t, raid.Fields, 2)
	assert.Equal(t, "Next up", raid.Fields[1].Name)
	assert.Contains(t, raid.Fields[1].Value, "**Tony Blair**")
	assert.Equal(t, PublicURL+"/bosses/blair.png", raid.Thumbnail.URL)
	assert.Equal(t, 0xe65a5a, raid.Color)
	find := sent[1].Embeds[0]
	assert.Equal(t, "dk found an Ancient armour", find.Title)
	assert.Equal(t, "Dropped by Boss 5", find.Description)
	assert.Equal(t, 0x46c7c7, find.Color)

	require.NoError(t, p.tick())
	assert.Len(t, sent, 2, "nothing new, and no second intro")
	assert.Equal(t, []string{"/kills?after=0", "/kills?after=0", "/kills?after=5"}, asked, "the first call finds a new database")
}

func TestTickStartsAgainOnANewDatabase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Slop-DB", "db2")
		if r.URL.Path == "/raid" {
			w.Write([]byte(raidNow))
			return
		}
		if r.URL.Query().Get("after") == "0" {
			w.Write([]byte(kills))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	store := fakeStore{}
	require.NoError(t, store.SetValue(cursorKey, cursor{DB: "db1", After: 40}))
	var sent int
	p := &poster{config: &Service{URL: srv.URL, Store: store}, client: srv.Client(),
		send: func(m *discordgo.MessageSend) error { sent++; return nil }}
	require.NoError(t, p.tick())
	assert.Equal(t, 3, sent, "an intro for the new game, then its kills")
	var cur cursor
	_, err := store.GetValue(cursorKey, &cur)
	require.NoError(t, err)
	assert.Equal(t, cursor{DB: "db2", After: 5}, cur)
}

func TestTickRetriesAFailedPost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Slop-DB", "db1")
		if r.URL.Path == "/raid" {
			w.Write([]byte(raidNow))
			return
		}
		if r.URL.Query().Get("after") == "0" {
			w.Write([]byte(kills))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	store := fakeStore{}
	fail := true
	var sent int
	p := &poster{config: &Service{URL: srv.URL, Store: store}, client: srv.Client(),
		send: func(m *discordgo.MessageSend) error {
			if fail {
				return errors.New("discord down")
			}
			sent++
			return nil
		}}
	assert.Error(t, p.tick())
	var cur cursor
	_, err := store.GetValue(cursorKey, &cur)
	require.NoError(t, err)
	assert.Zero(t, cur.After, "nothing posted yet")
	fail = false
	require.NoError(t, p.tick())
	assert.Equal(t, 3, sent, "the intro and both kills, once Discord is back")
}

func TestRaidWithoutRareDropsIsRed(t *testing.T) {
	var k Kill
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"raid","boss":"Raid boss 2","drops":[{"name":"a","item":"Junk weapon","rarity":0,"color":"#8a8f98"}]}`), &k))
	e := embed(k)
	assert.Equal(t, 0xe5564d, e.Color)
	assert.Empty(t, e.Fields)
}

func TestVariantKills(t *testing.T) {
	var k Kill
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"ladder","boss":"Mecha-Bush","user":"dk","drops":[{"name":"dk","item":"Junk Railgun","rarity":0}]}`), &k))
	assert.Equal(t, "dk beat Mecha-Bush", embed(k).Title)
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"ladder","boss":"Void-Putin","user":"dk","drops":[{"name":"dk","item":"Mythic Railgun","rarity":6,"color":"#e65a5a","notable":true}]}`), &k))
	e := embed(k)
	assert.Equal(t, "dk beat Void-Putin and found a Mythic Railgun", e.Title)
	assert.Equal(t, 0xe65a5a, e.Color)
}

func TestArticle(t *testing.T) {
	assert.Equal(t, "a Mythic weapon", article("Mythic weapon"))
	assert.Equal(t, "an Ultimate pet", article("Ultimate pet"))
	assert.Equal(t, "an Eternal trinket", article("Eternal trinket"))
	assert.Equal(t, "Bush's WMD", article("Bush's WMD"))
}

func TestCommas(t *testing.T) {
	assert.Equal(t, "999", commas(999))
	assert.Equal(t, "1,000", commas(1000))
	assert.Equal(t, "1,234,567", commas(1234567))
}

func TestNewsPostsOneLiners(t *testing.T) {
	news := map[string]string{
		"0": `[{"id":1,"text":"☠️ Thatcher flattens Megz."},{"id":2,"text":"💢 Mecha-Blair flies into a rage and goes for dk: 160 damage."}]`,
		"2": `[]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Slop-DB", "db1")
		require.Equal(t, "/news", r.URL.Path)
		w.Write([]byte(news[r.URL.Query().Get("after")]))
	}))
	defer srv.Close()
	store := fakeStore{}
	var sent []*discordgo.MessageSend
	p := &poster{config: &Service{URL: srv.URL, Store: store}, client: srv.Client(),
		send: func(m *discordgo.MessageSend) error { sent = append(sent, m); return nil }}

	require.NoError(t, p.news())
	require.Len(t, sent, 1, "together in one message")
	assert.Equal(t, "☠️ Thatcher flattens Megz.\n💢 Mecha-Blair flies into a rage and goes for dk: 160 damage.", sent[0].Content)
	require.NoError(t, p.news())
	assert.Len(t, sent, 1, "nothing new")
	var cur cursor
	_, err := store.GetValue(newsKey, &cur)
	require.NoError(t, err)
	assert.Equal(t, cursor{DB: "db1", After: 2}, cur)

	// A failed send is tried again.
	store = fakeStore{}
	p.config.Store = store
	p.send = func(*discordgo.MessageSend) error { return errors.New("discord down") }
	assert.Error(t, p.news())
	cur = cursor{}
	_, err = store.GetValue(newsKey, &cur)
	require.NoError(t, err)
	assert.Equal(t, int64(0), cur.After)
}

func TestWasSent(t *testing.T) {
	now := time.Now()
	noteSent("🏷️ a listing", now)
	assert.False(t, WasSent("something else", now))
	assert.True(t, WasSent("🏷️ a listing", now.Add(time.Second)))
	assert.False(t, WasSent("🏷️ a listing", now.Add(time.Second)), "once only")
	noteSent("old", now)
	assert.False(t, WasSent("old", now.Add(sentTTL+time.Second)), "forgotten")
	assert.False(t, WasSent("", now))
}
