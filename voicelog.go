package main

import (
	"strconv"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
	log "github.com/sirupsen/logrus"
)

// Voice ticks (11 Dec 2026, for slopmaster): every voiceTickEvery, each
// person talking in a voice channel with at least one other person gets a
// line in the message log with Type voiceTickType and VoiceSeconds set.
// "Talking" means not muted or deafened, by themselves or the server, and
// not in the AFK channel. discstats and hearth ignore these lines (an
// unknown type; a voice channel).
const (
	voiceTickType  = 1000 // not a Discord message type
	voiceTickEvery = time.Minute
	// voiceTickMax caps one tick's seconds, so a stall (or a sleep) doesn't
	// count as hours in voice.
	voiceTickMax = 2 * 60
)

// runVoiceLog writes voice ticks to the log until the process ends.
func runVoiceLog(dg *discordgo.Session, l *messageLog, every time.Duration) {
	last := time.Now()
	seen, ticking := -1, -1
	for now := range time.Tick(every) {
		secs := min(int(now.Sub(last).Seconds()+0.5), voiceTickMax)
		last = now
		ticks := voiceTicks(dg.State, now, secs)
		for _, r := range ticks {
			l.write(r)
		}
		// Say when voice changes, so it's easy to see ticks are flowing.
		if n := inVoice(dg.State); n != seen || len(ticks) != ticking {
			log.Infof("voice: %d in voice channels, %d earning", n, len(ticks))
			seen, ticking = n, len(ticks)
		}
	}
}

// inVoice counts everyone in a voice channel, in every guild.
func inVoice(st *discordgo.State) int {
	if st == nil {
		return 0
	}
	st.RLock()
	defer st.RUnlock()
	n := 0
	for _, g := range st.Guilds {
		n += len(g.VoiceStates)
	}
	return n
}

// voiceTicks is one tick's lines: one per person talking with company.
func voiceTicks(st *discordgo.State, now time.Time, secs int) []messageRecord {
	if st == nil || secs <= 0 {
		return nil
	}
	st.RLock()
	defer st.RUnlock()
	var out []messageRecord
	for _, g := range st.Guilds {
		talking := map[string][]*discordgo.VoiceState{}
		for _, vs := range g.VoiceStates {
			if vs.ChannelID == "" || vs.ChannelID == g.AfkChannelID ||
				vs.SelfMute || vs.SelfDeaf || vs.Mute || vs.Deaf || isBot(g, vs) {
				continue
			}
			talking[vs.ChannelID] = append(talking[vs.ChannelID], vs)
		}
		for ch, people := range talking {
			if len(people) < 2 {
				continue
			}
			for _, vs := range people {
				out = append(out, messageRecord{
					ID:           strconv.FormatUint(tickID(now), 10),
					GuildID:      g.ID,
					ChannelID:    ch,
					AuthorID:     vs.UserID,
					AuthorName:   memberName(g, vs),
					Type:         voiceTickType,
					Timestamp:    now.UTC(),
					VoiceSeconds: secs,
				})
			}
		}
	}
	return out
}

// member finds a voice state's member: on the state itself, or in the guild.
func member(g *discordgo.Guild, vs *discordgo.VoiceState) *discordgo.Member {
	if vs.Member != nil && vs.Member.User != nil {
		return vs.Member
	}
	for _, m := range g.Members {
		if m.User != nil && m.User.ID == vs.UserID {
			return m
		}
	}
	return nil
}

func isBot(g *discordgo.Guild, vs *discordgo.VoiceState) bool {
	m := member(g, vs)
	return m != nil && m.User.Bot
}

// memberName is the name slopmaster shows: nickname, display name or username.
func memberName(g *discordgo.Guild, vs *discordgo.VoiceState) string {
	m := member(g, vs)
	switch {
	case m == nil:
		return vs.UserID
	case m.Nick != "":
		return m.Nick
	case m.User.GlobalName != "":
		return m.User.GlobalName
	}
	return m.User.Username
}

// tickSeq makes tick IDs unique within a millisecond.
var tickSeq atomic.Uint64

// tickID is a snowflake-shaped ID for a voice tick at t, so its ID sorts
// with message IDs by time. slopmaster keeps a separate cursor for ticks.
func tickID(t time.Time) uint64 {
	const discordEpochMs = 1420070400000
	return uint64(t.UnixMilli()-discordEpochMs)<<22 | tickSeq.Add(1)&0x3fffff
}
