// Package slop is the /slop command: a private login link to the
// Slopmaster page (slop.0x48.io), the idle boss game powered by chat.
package slop

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/seventy-two/evelyn/slash"
)

// LinkLife is how long a link works for.
const LinkLife = 15 * time.Minute

// Service is the config: the game's public address and the key its links
// are signed with (SLOPMASTER_LINK_KEY, shared with slopmaster).
type Service struct {
	URL string
	Key string
	Now func() time.Time // time.Now if nil
}

// SlashCommands is /slop, answered only to the person who uses it.
func SlashCommands(s *Service) []*slash.Command {
	return []*slash.Command{{
		Name:        "slop",
		Description: "Your own Slopmaster link: your boss, loot and gear (only you see it)",
		Private:     s.reply,
	}}
}

func (s *Service) reply(userID, name string) string {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	token := Sign([]byte(s.Key), userID, name, now().Add(LinkLife))
	return fmt.Sprintf("Your Slopmaster link (works for %d minutes, only you can see this):\n%s/login?t=%s",
		int(LinkLife.Minutes()), strings.TrimSuffix(s.URL, "/"), token)
}

// Sign makes a login token: base64url(JSON claims) "." base64url(HMAC-SHA256).
// slopmaster's SignLink/VerifyLink are the other half; the two must match.
func Sign(key []byte, userID, name string, expires time.Time) string {
	body, _ := json.Marshal(struct {
		User    string `json:"u"`
		Name    string `json:"n"`
		Expires int64  `json:"e"`
	}{userID, name, expires.Unix()})
	p := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
