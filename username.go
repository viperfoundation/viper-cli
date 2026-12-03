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

	"github.com/xssnick/tonutils-go/tl"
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
	if err := c.query(ctx, 16384, req, &resp); err != nil {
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

// Set and read my own username: the app's SetUsername and GetUserInfo (tonwhisper.go:399, 428; relayServer/main.go:3177, 3379).
// No signature of its own: the relay checks that owner_pub_key is the key of the ADNL peer that asks.
type SetUsernameRequest struct {
	OwnerPubKey string `tl:"string"`
	Username    string `tl:"string"`
	MessageID   []byte `tl:"int256"`
}

type SetUsernameResponse struct {
	Success   bool   `tl:"bool"`
	Message   string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

type GetUserInfoRequest struct {
	OwnerPubKey string `tl:"string"`
	MessageID   []byte `tl:"int256"`
}

type GetUserInfoResponse struct {
	Success   bool   `tl:"bool"`
	UserInfo  string `tl:"string"`
	MessageID []byte `tl:"int256"`
}

func init() {
	tl.Register(SetUsernameRequest{}, "chat.set_username_request owner_pub_key:string username:string message_id:int256 = chat.SetUsernameRequest")
	tl.Register(SetUsernameResponse{}, "chat.set_username_response success:bool message:string message_id:int256 = chat.SetUsernameResponse")
	tl.Register(GetUserInfoRequest{}, "chat.get_user_info_request owner_pub_key:string message_id:int256 = chat.GetUserInfoRequest")
	tl.Register(GetUserInfoResponse{}, "chat.get_user_info_response success:bool user_info:string message_id:int256 = chat.GetUserInfoResponse")
}

// checkOwnUsername applies the relay's rules before sending (4-32 characters, no .ton) on top of usernameRe.
// "" is valid: it removes the username.
func checkOwnUsername(s string) (string, error) {
	s = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
	switch {
	case s == "":
		return "", nil
	case len(s) < 4 || len(s) > 32:
		return "", fmt.Errorf("a username is 4-32 characters")
	case strings.HasSuffix(s, ".ton"):
		return "", fmt.Errorf(".ton names are reserved for TON DNS")
	case !usernameRe.MatchString(s):
		return "", fmt.Errorf("a username uses letters a-z, digits, _ . - only")
	}
	return s, nil
}

// SetUsername registers (or, with "", removes) my @username. The relay's refusal text (taken, invalid) comes back as the error.
func (c *ClientRelay) SetUsername(name string) error {
	name, err := checkOwnUsername(name)
	if err != nil {
		return err
	}
	req := SetUsernameRequest{OwnerPubKey: publicKeyToHex(c.publicKey), Username: name, MessageID: make([]byte, 32)}
	rand.Read(req.MessageID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp SetUsernameResponse
	if err := c.query(ctx, 1024, req, &resp); err != nil {
		return fmt.Errorf("could not reach the relay: %v", err)
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Message)
	}
	return nil
}

// MyUsername is the username the relay holds for my key ("" when none).
func (c *ClientRelay) MyUsername() (string, error) {
	req := GetUserInfoRequest{OwnerPubKey: publicKeyToHex(c.publicKey), MessageID: make([]byte, 32)}
	rand.Read(req.MessageID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp GetUserInfoResponse
	if err := c.query(ctx, 4096, req, &resp); err != nil {
		return "", err
	}
	if !resp.Success {
		return "", nil // the relay has no record of this key yet
	}
	var u User
	if err := json.Unmarshal([]byte(resp.UserInfo), &u); err != nil {
		return "", err
	}
	return u.Username, nil
}
