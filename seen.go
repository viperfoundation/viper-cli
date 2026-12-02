package main

// Replay protection (SECURITY-FINDINGS.md F2), client-side, no protocol change: the (sender, message id) of every
// message already shown, kept in seen_messages.json next to the key files. Bounded two ways: entries older than
// seenWindow (by OUR receive time — the message's own Timestamp is relay-controlled, F3) and at most seenMax entries,
// oldest out. shortcut: a replay older than the window, or pushed out by seenMax newer ids, opens again; upgrade by
// authenticating time and id in the AAD (an app-side protocol change).

import (
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"sort"
	"sync"
	"time"
)

const (
	seenFile   = "seen_messages.json"
	seenWindow = 30 * 24 * time.Hour
	seenMax    = 5000
)

type seenSet struct {
	mu   sync.Mutex
	path string           // "" = memory only (-temp)
	at   map[string]int64 // seenKey → unix time we first showed it
}

func seenKey(peer string, id []byte) string { return peer + "|" + hex.EncodeToString(id) }

// loadSeenSet reads the set from path; a missing or unreadable file starts empty (replays inside it would open again).
func loadSeenSet(path string) *seenSet {
	s := &seenSet{path: path, at: map[string]int64{}}
	if path == "" {
		return s
	}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &s.at); err != nil {
			log.Printf("%s %s unreadable, starting an empty seen-set: %v", tag("warn"), path, err)
			s.at = map[string]int64{}
		}
	}
	return s
}

func (s *seenSet) has(peer string, id []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.at[seenKey(peer, id)]
	return ok
}

// addIfNew records the message and reports true only if it was not recorded yet: the check and the insert are one step,
// so two paths delivering the same id at once show it once (review 4).
func (s *seenSet) addIfNew(peer string, id []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.at[seenKey(peer, id)]; ok {
		return false
	}
	s.addLocked(peer, id)
	return true
}

// add records a shown message, applies both bounds and writes the file (temp file + rename: never half-written).
func (s *seenSet) add(peer string, id []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addLocked(peer, id)
}

func (s *seenSet) addLocked(peer string, id []byte) {
	now := time.Now()
	s.at[seenKey(peer, id)] = now.Unix()
	cut := now.Add(-seenWindow).Unix()
	for k, t := range s.at {
		if t < cut {
			delete(s.at, k)
		}
	}
	if over := len(s.at) - seenMax; over > 0 {
		keys := make([]string, 0, len(s.at))
		for k := range s.at {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return s.at[keys[i]] < s.at[keys[j]] })
		for _, k := range keys[:over] {
			delete(s.at, k)
		}
	}
	if s.path == "" {
		return
	}
	data, _ := json.Marshal(s.at)
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		log.Printf("%s seen-set not saved: %v", tag("warn"), err)
		return
	}
	if err := os.Rename(tmp, s.path); err != nil {
		log.Printf("%s seen-set not saved: %v", tag("warn"), err)
	}
}
