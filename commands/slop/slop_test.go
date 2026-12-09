package slop

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignMatchesSlopmaster(t *testing.T) {
	// The same token slopmaster's SignLink makes for these claims (its
	// tests check VerifyLink against it).
	tok := Sign([]byte("secret"), "a", "Ann", time.Unix(1765281600, 0))
	assert.Equal(t, "eyJ1IjoiYSIsIm4iOiJBbm4iLCJlIjoxNzY1MjgxNjAwfQ.tiuOiSRD5r8W4EfH-gD5Idy7Tqtq6rsva8p_pnSU4MY", tok)
}

func TestReply(t *testing.T) {
	s := &Service{URL: "https://slop.example/", Key: "k", Now: func() time.Time { return time.Unix(1000, 0) }}
	cmds := SlashCommands(s)
	require.Len(t, cmds, 1)
	assert.Equal(t, "slop", cmds[0].Name)
	out := cmds[0].Private("123", "Megz")
	assert.Contains(t, out, "https://slop.example/login?t="+Sign([]byte("k"), "123", "Megz", time.Unix(1000, 0).Add(LinkLife)))
	assert.Contains(t, out, "15 minutes")
}
