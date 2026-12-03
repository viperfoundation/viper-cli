package main

// A fake phone and radio: the app's GATT table and consent gate (BluetoothDiscovery.swift responder side) over memory.

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

type fakePhone struct {
	priv    ed25519.PrivateKey
	addr    string
	mtu     int
	refuse  int // refuse this many HELLOs (consent not given yet)
	mu      sync.Mutex
	hellos  int
	crypto  *bleCrypto
	reply   []byte
	nonce   []byte
	notify  func([]byte)
	asm     bleAssembler
	got     []bleChat // messages received from the CLI
	acks    []string
	noFast  bool
	conns   int
	lastKey string
}

func newFakePhone(mtu int) *fakePhone {
	_, p, _ := ed25519.GenerateKey(rand.Reader)
	return &fakePhone{priv: p, addr: "phone-1", mtu: mtu}
}

func (p *fakePhone) pub() []byte { return []byte(p.priv.Public().(ed25519.PublicKey)) }

func (p *fakePhone) Scan(ctx context.Context, found func(bleAdvert)) error {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			found(bleAdvert{ID: p.addr, RSSI: -50})
		}
	}
}

func (p *fakePhone) Dial(ctx context.Context, id string) (bleConn, error) {
	if id != p.addr {
		return nil, errors.New("no such device")
	}
	p.mu.Lock()
	p.conns++
	p.mu.Unlock()
	return &fakeConn{p: p, gone: make(chan struct{})}, nil
}

type fakeConn struct {
	p    *fakePhone
	gone chan struct{}
	once sync.Once
}

func (c *fakeConn) Has(u string) bool     { return !(c.p.noFast && u == bleFastInboxUUID) }
func (c *fakeConn) MaxWrite() int         { return c.p.mtu }
func (c *fakeConn) Gone() <-chan struct{} { return c.gone }
func (c *fakeConn) Close()                { c.once.Do(func() { close(c.gone) }) }

func (c *fakeConn) Read(u string) ([]byte, error) {
	p := c.p
	p.mu.Lock()
	defer p.mu.Unlock()
	switch u {
	case bleIdentityUUID:
		return p.pub(), nil
	case bleProofUUID:
		return append([]byte{1}, ed25519.Sign(p.priv, bleProofMessage(p.nonce, p.pub()))...), nil
	case bleSessionUUID:
		if p.reply == nil {
			return nil, errors.New("no reply")
		}
		return p.reply, nil
	}
	return nil, errors.New("not readable")
}

func (c *fakeConn) Notify(u string, fn func([]byte)) error {
	c.p.mu.Lock()
	c.p.notify = fn
	c.p.mu.Unlock()
	return nil
}

func (c *fakeConn) Write(u string, data []byte, noResp bool) error {
	p := c.p
	p.mu.Lock()
	defer p.mu.Unlock()
	switch u {
	case bleChallengeUUID:
		p.nonce = append([]byte(nil), data...)
	case bleSessionUUID: // HELLO
		p.hellos++
		if p.hellos <= p.refuse {
			return errors.New("ATT write not permitted") // the consent gate: .writeNotPermitted
		}
		initiator, ephI, err := bleParseHello(data, p.pub())
		if err != nil {
			return err
		}
		p.lastKey = string(initiator)
		eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
		ephR := eph.PublicKey().Bytes()
		sig := ed25519.Sign(p.priv, bleReplyMessage(p.pub(), ephR, initiator, ephI))
		p.reply = append(append([]byte{1}, ephR...), sig...)
		p.crypto, err = newBLECrypto(false, eph, ephI, initiator, ephI, p.pub(), ephR)
		return err
	case bleInboxUUID, bleFastInboxUUID:
		if p.crypto == nil {
			return errors.New("no session")
		}
		for _, body := range p.asm.feed(data, p.crypto.lastRecv, p.crypto.haveLastRecv) {
			plain, err := p.crypto.open(body)
			if err != nil {
				continue
			}
			if m, ok := bleParseChat(plain); ok && m.T == "msg" {
				p.got = append(p.got, m)
				ack, _ := json.Marshal(bleChat{T: "ack", ID: m.ID})
				p.sendLocked(ack)
			} else if ok {
				p.acks = append(p.acks, m.ID)
			}
		}
	}
	return nil
}

func (p *fakePhone) sendLocked(payload []byte) {
	frame, _ := p.crypto.seal(payload)
	for _, ch := range bleChunks(frame, p.mtu) {
		p.notify(ch)
	}
}

// Say sends a chat message from the phone to the CLI.
func (p *fakePhone) Say(id, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, _ := json.Marshal(bleChat{T: "msg", ID: id, TS: 1700000000000, Text: text})
	p.sendLocked(b)
}

func (p *fakePhone) received() []bleChat {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]bleChat(nil), p.got...)
}
