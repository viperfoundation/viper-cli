package main

// Bluetooth LE transport (SPEC-BLE.md): scan for the Viper service, prove the peer's key (challenge/proof), open an
// end-to-end encrypted session as the INITIATOR (central) and carry chat messages with acks. The radio sits behind
// bleRadio (ble_radio_tinygo.go for real hardware, a fake in the tests). Role: central only, see SPEC-BLE.md section 7.

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// bleAdvert is one sighting of a Viper advertisement; ID is the radio's address for it (a UUID on macOS, a MAC elsewhere).
type bleAdvert struct {
	ID   string
	RSSI int
}

type bleRadio interface {
	// Scan reports adverts of the Viper service until ctx ends.
	Scan(ctx context.Context, found func(bleAdvert)) error
	Dial(ctx context.Context, id string) (bleConn, error)
}

// bleConn is one GATT connection to a peripheral; characteristics are addressed by UUID across both Viper services.
type bleConn interface {
	Has(uuid string) bool
	Read(uuid string) ([]byte, error)
	Write(uuid string, data []byte, noResponse bool) error
	Notify(uuid string, fn func([]byte)) error
	MaxWrite() int
	Gone() <-chan struct{} // closed when the connection ends
	Close()
}

// Timings of the app (BluetoothDiscovery.swift:306-322, BluetoothLinkConsent.swift:30-35).
const (
	blePeerTTL      = 25 * time.Second
	bleReverify     = 60 * time.Second
	bleHandshakeTO  = 20 * time.Second
	bleScanRestart  = 10 * time.Second
	bleRequestWin   = 60 * time.Second
	bleChatRetry    = 6 * time.Second
	bleChatMaxTries = 4
	bleChatMaxAge   = 120 * time.Second
	bleMaxProbes    = 3
)

var bleRetryDelay = 3 * time.Second // a refused Connect is retried this soon (a var: tests shorten it)

// bleNearby is a verified peer in range.
type bleNearby struct {
	Key    string // lower-case hex Ed25519 key
	RSSI   int
	Seen   time.Time
	Linked bool
	Asked  bool // our Connect is open
}

type bleEngine struct {
	radio bleRadio
	priv  ed25519.PrivateKey
	pub   []byte
	logf  func(format string, args ...any)

	// Host callbacks. onMessage returns true once the host took the message (only then is it acked).
	onMessage func(peer, id string, at time.Time, text string) bool
	onAck     func(peer, id string)
	onLink    func(peer string, up bool)

	mu       sync.Mutex
	nearby   map[string]*bleNearby   // by key
	addrOf   map[string]string       // key → last radio address
	verified map[string]verifiedAddr // radio address → key
	want     map[string]time.Time    // open Connects: key → give-up time
	paired   map[string]bool         // a link was up once: redialled until Disconnect
	links    map[string]*bleLink
	probing  map[string]bool // addresses with a probe in flight
	sem      chan struct{}
	unacked  map[string]map[string]*blePending // key → id → pending
	waiters  map[string]chan struct{}          // id → closed on ack
}

type verifiedAddr struct {
	key string
	at  time.Time
}

type blePending struct {
	payload []byte
	first   time.Time
	sentAt  time.Time
	tries   int
}

type bleLink struct {
	key    string
	conn   bleConn
	crypto *bleCrypto
	asm    bleAssembler
	out    chan []byte // sealed frames
	in     chan []byte // raw notify chunks
	inbox  string
	noResp bool
	done   chan struct{}
	once   sync.Once
	sealMu sync.Mutex // counter order = queue order
}

func newBLEEngine(radio bleRadio, priv ed25519.PrivateKey) *bleEngine {
	return &bleEngine{
		radio: radio, priv: priv, pub: []byte(priv.Public().(ed25519.PublicKey)),
		logf:   log.Printf,
		nearby: map[string]*bleNearby{}, addrOf: map[string]string{}, verified: map[string]verifiedAddr{},
		want: map[string]time.Time{}, paired: map[string]bool{}, links: map[string]*bleLink{},
		probing: map[string]bool{}, sem: make(chan struct{}, bleMaxProbes),
		unacked: map[string]map[string]*blePending{}, waiters: map[string]chan struct{}{},
	}
}

func (e *bleEngine) log(f string, a ...any) { e.logf("[ble] "+f, a...) }

// Run scans and links until ctx ends. A scan that fails (Bluetooth off, no permission) is returned.
func (e *bleEngine) Run(ctx context.Context) error {
	go e.maintain(ctx)
	for ctx.Err() == nil {
		sctx, cancel := context.WithTimeout(ctx, bleScanRestart)
		err := e.radio.Scan(sctx, e.sighted(ctx))
		cancel()
		if err != nil && ctx.Err() == nil {
			return err
		}
	}
	return nil
}

func (e *bleEngine) sighted(ctx context.Context) func(bleAdvert) {
	return func(a bleAdvert) {
		e.mu.Lock()
		if v, ok := e.verified[a.ID]; ok && (time.Since(v.at) < bleReverify || e.links[v.key] != nil) {
			if n := e.nearby[v.key]; n != nil {
				n.RSSI, n.Seen = a.RSSI, time.Now()
			}
			e.mu.Unlock()
			return
		}
		if e.probing[a.ID] {
			e.mu.Unlock()
			return
		}
		e.probing[a.ID] = true
		e.mu.Unlock()
		go e.probe(ctx, a)
	}
}

// probe is discovery: connect, read identity, send a nonce, read and verify the proof. A peer we should link with
// keeps the connection and goes on to the session handshake.
func (e *bleEngine) probe(ctx context.Context, a bleAdvert) {
	defer func() { e.mu.Lock(); delete(e.probing, a.ID); e.mu.Unlock() }()
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	case <-ctx.Done():
		return
	}
	hctx, cancel := context.WithTimeout(ctx, bleHandshakeTO)
	defer cancel()
	conn, err := e.radio.Dial(hctx, a.ID)
	if err != nil {
		e.log("dial %s: %v", a.ID, err)
		return
	}
	keep := false
	defer func() {
		if !keep {
			conn.Close()
		}
	}()
	key, err := e.discover(conn)
	if err != nil {
		e.log("discovery of %s failed: %v", a.ID, err)
		return
	}
	hexKey := hex.EncodeToString(key)
	e.mu.Lock()
	e.verified[a.ID] = verifiedAddr{hexKey, time.Now()}
	e.addrOf[hexKey] = a.ID
	n := e.nearby[hexKey]
	if n == nil {
		n = &bleNearby{Key: hexKey}
		e.nearby[hexKey] = n
	}
	n.RSSI, n.Seen = a.RSSI, time.Now()
	linked := e.links[hexKey] != nil
	initiate := !linked && e.shouldInitiateLocked(hexKey)
	e.mu.Unlock()
	if !initiate || !conn.Has(bleSessionUUID) || !conn.Has(bleInboxUUID) || !conn.Has(bleOutboxUUID) {
		return
	}
	keep = true
	if err := e.openLink(ctx, conn, key); err != nil {
		e.log("link to %s: %v", hexKey[:8], err)
		conn.Close()
		e.mu.Lock()
		// While a request is open the attempt is retried soon, not after the reverify interval.
		if v, ok := e.verified[a.ID]; ok {
			e.verified[a.ID] = verifiedAddr{v.key, time.Now().Add(bleRetryDelay - bleReverify)}
		}
		e.mu.Unlock()
	}
}

func (e *bleEngine) discover(c bleConn) ([]byte, error) {
	for _, u := range []string{bleIdentityUUID, bleChallengeUUID, bleProofUUID} {
		if !c.Has(u) {
			return nil, fmt.Errorf("characteristic %s missing", u[len(u)-4:])
		}
	}
	id, err := c.Read(bleIdentityUUID)
	if err != nil || len(id) != 32 {
		return nil, fmt.Errorf("identity: %v (%d bytes)", err, len(id))
	}
	if string(id) == string(e.pub) {
		return nil, errors.New("own key")
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	if err := c.Write(bleChallengeUUID, nonce, false); err != nil {
		return nil, fmt.Errorf("challenge: %w", err)
	}
	proof, err := c.Read(bleProofUUID)
	if err != nil {
		return nil, fmt.Errorf("proof: %w", err)
	}
	if !bleVerifyProof(proof, nonce, id) {
		return nil, errors.New("proof invalid")
	}
	return id, nil
}

// openLink runs the session handshake as initiator (BluetoothSession.swift:5-26) on a verified connection.
func (e *bleEngine) openLink(ctx context.Context, c bleConn, peer []byte) error {
	key := hex.EncodeToString(peer)
	l := &bleLink{key: key, conn: c, out: make(chan []byte, 64), in: make(chan []byte, 256), done: make(chan struct{}),
		inbox: bleInboxUUID, noResp: false}
	if c.Has(bleFastInboxUUID) { // the side-car: writes without a response, several packets per connection event
		l.inbox, l.noResp = bleFastInboxUUID, true
	}
	// Subscribe first so the responder can push as soon as it has keys.
	if err := c.Notify(bleOutboxUUID, func(b []byte) {
		select {
		case l.in <- append([]byte(nil), b...):
		default: // the reader is far behind; the assembler resynchronises on a frame start
		}
	}); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	ephI := eph.PublicKey().Bytes()
	if err := c.Write(bleSessionUUID, bleHello(e.priv, ephI, peer), false); err != nil {
		// A refusal (their consent gate said no) voids a remembered pairing: no redial every 3 s.
		e.mu.Lock()
		delete(e.paired, key)
		e.mu.Unlock()
		return fmt.Errorf("HELLO refused or failed: %w", err)
	}
	reply, err := c.Read(bleSessionUUID)
	if err != nil {
		return fmt.Errorf("reading REPLY: %w", err)
	}
	ephR, err := bleParseReply(reply, peer, e.pub, ephI)
	if err != nil {
		return err
	}
	if l.crypto, err = newBLECrypto(true, eph, ephR, e.pub, ephI, peer, ephR); err != nil {
		return err
	}
	e.mu.Lock()
	if e.links[key] != nil { // raced with another probe of the same peer
		e.mu.Unlock()
		return errors.New("already linked")
	}
	e.links[key] = l
	delete(e.want, key)
	e.paired[key] = true
	if n := e.nearby[key]; n != nil {
		n.Linked = true
	}
	e.mu.Unlock()
	e.log("link UP with %s (initiator)", key[:8])
	go e.reader(l)
	go e.writer(l)
	go func() { // the link ends with the connection
		select {
		case <-c.Gone():
		case <-l.done:
		case <-ctx.Done():
		}
		e.drop(l, "connection ended")
	}()
	if e.onLink != nil {
		e.onLink(key, true)
	}
	e.resend(l, true) // messages that went out on a link that died before their ack
	return nil
}

func (e *bleEngine) drop(l *bleLink, why string) {
	l.once.Do(func() {
		close(l.done)
		l.conn.Close()
		e.mu.Lock()
		if e.links[l.key] == l {
			delete(e.links, l.key)
			if n := e.nearby[l.key]; n != nil {
				n.Linked = false
			}
			// It stays paired, so it is redialled; forget the verification so the next advert probes again.
			for a, v := range e.verified {
				if v.key == l.key {
					delete(e.verified, a)
				}
			}
		}
		e.mu.Unlock()
		e.log("link DOWN with %s: %s", l.key[:8], why)
		if e.onLink != nil {
			e.onLink(l.key, false)
		}
	})
}

func (e *bleEngine) reader(l *bleLink) {
	damage := 0
	for {
		select {
		case <-l.done:
			return
		case chunk := <-l.in:
			before := l.asm.Discarded
			for _, body := range l.asm.feed(chunk, l.crypto.lastRecv, l.crypto.haveLastRecv) {
				plain, err := l.crypto.open(body)
				if err != nil { // a damaged frame is skipped, not fatal: retries cover it
					e.log("link %s: frame skipped: %v", l.key[:8], err)
					if damage++; damage >= 12 {
						e.drop(l, "stream keeps failing to authenticate")
						return
					}
					continue
				}
				e.handle(l, plain)
			}
			if l.asm.Discarded != before {
				e.log("link %s: piece out of step, discarded until the next frame start", l.key[:8])
			}
		}
	}
}

func (e *bleEngine) handle(l *bleLink, plain []byte) {
	c, ok := bleParseChat(plain)
	if !ok {
		return // CAPS, bulk and ranging frames: not spoken here
	}
	switch c.T {
	case "ack":
		e.mu.Lock()
		delete(e.unacked[l.key], c.ID)
		if w := e.waiters[c.ID]; w != nil {
			close(w)
			delete(e.waiters, c.ID)
		}
		e.mu.Unlock()
		if e.onAck != nil {
			e.onAck(l.key, c.ID)
		}
	case "msg":
		at := time.Now()
		if c.TS > 0 {
			at = time.UnixMilli(c.TS)
		}
		// Acked only once the host has taken it; unacked, the sender re-sends.
		if e.onMessage == nil || !e.onMessage(l.key, c.ID, at, c.Text) {
			return
		}
		if ack, err := json.Marshal(bleChat{T: "ack", ID: c.ID}); err == nil {
			e.enqueue(l, ack)
		}
	}
}

func (e *bleEngine) enqueue(l *bleLink, payload []byte) {
	l.sealMu.Lock()
	defer l.sealMu.Unlock()
	frame, err := l.crypto.seal(payload)
	if err != nil {
		e.log("payload not sealed: %v", err)
		return
	}
	select {
	case l.out <- frame:
	case <-l.done:
	}
}

// writer puts frames on the air in MTU-sized chunks (BluetoothDiscovery.swift:1609-1672).
func (e *bleEngine) writer(l *bleLink) {
	for {
		select {
		case <-l.done:
			return
		case frame := <-l.out:
			for _, ch := range bleChunks(frame, l.conn.MaxWrite()) {
				if err := l.conn.Write(l.inbox, ch, l.noResp); err != nil {
					e.drop(l, "write failed: "+err.Error())
					return
				}
			}
		}
	}
}

// Send queues a chat message on the link with peer and waits up to wait for its ack. False = no link or no ack in
// time (the caller falls back to another route under the same id; the engine keeps retrying on the link).
func (e *bleEngine) Send(peer, id, text string, wait time.Duration) bool {
	peer = strings.ToLower(peer)
	e.mu.Lock()
	l := e.links[peer]
	if l == nil {
		e.mu.Unlock()
		return false
	}
	payload, err := json.Marshal(bleChat{T: "msg", ID: id, TS: time.Now().UnixMilli(), Text: text})
	if err != nil || len(payload) > bleMaxFrameBody {
		e.mu.Unlock()
		return false
	}
	now := time.Now()
	if e.unacked[peer] == nil {
		e.unacked[peer] = map[string]*blePending{}
	}
	e.unacked[peer][id] = &blePending{payload: payload, first: now, sentAt: now, tries: 1}
	w := make(chan struct{})
	e.waiters[id] = w
	e.mu.Unlock()
	e.enqueue(l, payload)
	select {
	case <-w:
		return true
	case <-time.After(wait):
	case <-l.done:
	}
	e.mu.Lock()
	delete(e.waiters, id)
	e.mu.Unlock()
	return false
}

// resend repeats unacknowledged messages (chatRetryInterval 6 s, 4 tries, 120 s; the receiver merges by id).
func (e *bleEngine) resend(l *bleLink, force bool) {
	e.mu.Lock()
	var todo [][]byte
	for id, p := range e.unacked[l.key] {
		if time.Since(p.first) > bleChatMaxAge || p.tries >= bleChatMaxTries {
			delete(e.unacked[l.key], id)
			continue
		}
		if force || time.Since(p.sentAt) >= bleChatRetry {
			p.tries++
			p.sentAt = time.Now()
			todo = append(todo, p.payload)
		}
	}
	e.mu.Unlock()
	for _, p := range todo {
		e.enqueue(l, p)
	}
}

// maintain expires peers and requests, retries refused Connects and resends unacked chat.
func (e *bleEngine) maintain(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		e.mu.Lock()
		for k, n := range e.nearby {
			if e.links[k] == nil && now.Sub(n.Seen) > blePeerTTL {
				delete(e.nearby, k)
			}
		}
		for k, until := range e.want {
			if now.After(until) {
				delete(e.want, k)
				e.log("link request to %s expired", k[:8])
			}
		}
		links := make([]*bleLink, 0, len(e.links))
		for _, l := range e.links {
			links = append(links, l)
		}
		e.mu.Unlock()
		for _, l := range links {
			e.resend(l, false)
		}
	}
}

func (e *bleEngine) shouldInitiateLocked(key string) bool {
	if e.links[key] != nil {
		return false
	}
	if e.paired[key] {
		return true
	}
	until, ok := e.want[key]
	return ok && time.Now().Before(until)
}

// Request is the user's Connect: for bleRequestWin every sighting of that peer opens a link (the other side must allow it).
func (e *bleEngine) Request(key string) {
	key = strings.ToLower(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.want[key] = time.Now().Add(bleRequestWin)
	for a, v := range e.verified { // re-challenge at the next sighting instead of after the reverify interval
		if v.key == key {
			delete(e.verified, a)
		}
	}
	if n := e.nearby[key]; n != nil {
		n.Asked = true
	}
}

// Disconnect hangs up and stops redialling; the peer may still connect again.
func (e *bleEngine) Disconnect(key string) {
	key = strings.ToLower(key)
	e.mu.Lock()
	delete(e.want, key)
	delete(e.paired, key)
	l := e.links[key]
	e.mu.Unlock()
	if l != nil {
		e.drop(l, "disconnected by the user")
	}
}

func (e *bleEngine) Linked(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.links[strings.ToLower(key)] != nil
}

// Nearby lists the verified peers in range, strongest first.
func (e *bleEngine) Nearby() []bleNearby {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []bleNearby
	now := time.Now()
	for k, n := range e.nearby {
		c := *n
		c.Asked = now.Before(e.want[k]) && !c.Linked
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RSSI > out[j].RSSI })
	return out
}
