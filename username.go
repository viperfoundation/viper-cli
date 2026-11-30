package main

// Usernames: @name (or name.ton) → public key over the relay's search, the same call the app makes.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Wire types of the app's search (macos/mobile/tonwhisper.go: User, SearchUsersRequest, SearchUsersResponse).
type User struct {
	PubKey    string `json:"pub_key"`
	Username  string `json:"username"`
	Timestamp int64  `json:"timestamp"`
}

type SearchUsersRequest struct {
	OwnerPubKey string `tl:"string"`
	Query       string `tl:"string"`
	MessageID   []byte `tl:"int256"`
}

type SearchUsersResponse struct {
	Success   bool   `tl:"bool"`
	Users     string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

// usernameRe: what a username can be typed as here. Stricter than the relay (which takes any characters).
var usernameRe = regexp.MustCompile(`^[a-z0-9_.-]{1,32}$`)

// parsePeerRef reads what the user typed for a peer: a 64-hex public key (key), or @name, name or name.ton (name, lowercased).
func parsePeerRef(s string) (key, name string, err error) {
	s = strings.TrimSpace(s)
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return strings.ToLower(s), "", nil
	}
	name = strings.ToLower(strings.TrimPrefix(s, "@"))
	if !usernameRe.MatchString(name) {
		return "", "", fmt.Errorf("a public key is 64 hex characters, or a @username (letters, digits, _ . -)")
	}
	return "", name, nil
}

// LookupUsername resolves @name (or name.ton) to its public key. The relay answers with prefix and on-chain
// matches too, so only the exact name counts.
func (c *ClientRelay) LookupUsername(ref string) (string, error) {
	_, name, err := parsePeerRef(ref)
	if err != nil || name == "" {
		return "", fmt.Errorf("not a username: %q", ref)
	}
	req := SearchUsersRequest{OwnerPubKey: publicKeyToHex(c.publicKey), Query: name, MessageID: make([]byte, 32)}
	rand.Read(req.MessageID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp SearchUsersResponse
	if err := c.rldp.DoQuery(ctx, 16384, req, &resp); err != nil {
		return "", fmt.Errorf("lookup failed: %v", err)
	}
	if !resp.Success {
		return "", fmt.Errorf("the relay refused the lookup of %s", ref)
	}
	var users []User
	if err := json.Unmarshal([]byte(resp.Users), &users); err != nil {
		return "", fmt.Errorf("bad answer from the relay: %v", err)
	}
	for _, u := range users {
		if strings.ToLower(u.Username) == name {
			return strings.ToLower(u.PubKey), nil
		}
	}
	return "", fmt.Errorf("%s: not found", ref)
}

// resolvePeer returns the public key for a key or @name the user typed.
func (c *ClientRelay) resolvePeer(ref string) (string, error) {
	if key, _, err := parsePeerRef(ref); err == nil && key != "" {
		return key, nil
	}
	return c.LookupUsername(ref)
}
