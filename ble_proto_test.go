package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/hex"
	"testing"
)

// Golden bytes made by the app's own Swift code (BluetoothSession.swift compiled with CryptoKit; fixed seeds:
// Ed25519 initiator 0x01*32, responder 0x02*32; X25519 ephemerals 0x03*32 and 0x04*32). Ed25519 signatures and JSON key
// order are random in CryptoKit, so the signatures were checked, not compared; record bytes are deterministic.
const (
	goldIdI   = "8a88e3dd7409f195fd52db2d3cba5d72ca6709bf1d94121bf3748801b40f6f5c"
	goldIdR   = "8139770ea87d175f56a35466c34c7ecccb8d8a91b4ee37a25df60f5b8fc9b394"
	goldEphI  = "5dfedd3b6bd47f6fa28ee15d969d5bb0ea53774d488bdaf9df1c6e0124b3ef22"
	goldEphR  = "ac01b2209e86354fb853237b5de0f4fab13c7fcbf433a61c019369617fecf10b"
	goldHello = "018a88e3dd7409f195fd52db2d3cba5d72ca6709bf1d94121bf3748801b40f6f5c5dfedd3b6bd47f6fa28ee15d969d5bb0ea53774d488bdaf9df1c6e0124b3ef227f59bcb0255bcafa6ab0d0d20f6d36e91c5ac29c27cd90e3f9e25ff3e80ecef220ff8b45d37718f3afc67ea74d55bbc5966f761c5a2714c78173700fe7f34e0a"
	goldReply = "01ac01b2209e86354fb853237b5de0f4fab13c7fcbf433a61c019369617fecf10b5505a2226b2fa020312898d9cf45cd873e9482faa675f1ec6236dcb39db24378fd594336a88cdd840ef7442fb8cabe622893abe8fed3e1316a087e8bba825d0f"
	goldP1    = `{"id":"abababababababababababababababababababababababababababababababab","text":"hi","t":"msg","ts":1700000000000}`
	goldF1    = "008a0000000000000000081373942bd1d9cc234a19db42ac6cc5f109c399ea1b46753ca7797d418f9704d45e274a02227e84481610251dce1f81601f5b2c60fedf2eb2222e8b07e97dd2336c9a984fdd7203be3e29f4561286a37581ed76f6110e40fd7d7b48a7d0061af5e21e39d41792cbc625512e3c85c313878eed0c649e020bc5998db432b26a203a22"
	goldAck   = `{"id":"cd","t":"ack"}`
	goldF2    = "002d0000000000000001fdbfc0aa45dcf96801e2a88f98795dd72705ded44d269dd83971a6f8c000a839244fb0d8e0"
	goldG1    = "002d0000000000000000ec95eb6add51183bb9467afe8b6df2c95c62ba9a3daa1c0fc47f2bbc962c2be9688284baec"
	goldProof = "01a1ab472acadbea8a30264fb435da3aa338c85e8b96e005aa84a809ccdc389777055b67930cca782a17863820fdc2b5881f3dfd7b3bfd487194dddeeb79866106"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func goldKeys(t *testing.T) (ed25519.PrivateKey, ed25519.PrivateKey, *ecdh.PrivateKey, *ecdh.PrivateKey) {
	seed := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	ei, _ := ecdh.X25519().NewPrivateKey(seed(3))
	er, _ := ecdh.X25519().NewPrivateKey(seed(4))
	return ed25519.NewKeyFromSeed(seed(1)), ed25519.NewKeyFromSeed(seed(2)), ei, er
}

func TestBLEGoldenKeysMatchSwift(t *testing.T) {
	ski, skr, ei, er := goldKeys(t)
	for name, got := range map[string][]byte{goldIdI: ski.Public().(ed25519.PublicKey), goldIdR: skr.Public().(ed25519.PublicKey),
		goldEphI: ei.PublicKey().Bytes(), goldEphR: er.PublicKey().Bytes()} {
		if hex.EncodeToString(got) != name {
			t.Fatalf("key mismatch: %x vs %s", got, name)
		}
	}
}

func TestBLEGoldenHandshakeFromSwift(t *testing.T) {
	_, skr, _, _ := goldKeys(t)
	idI, idR, ephI, ephR := unhex(t, goldIdI), unhex(t, goldIdR), unhex(t, goldEphI), unhex(t, goldEphR)
	// the app's HELLO verifies, and parses to the same keys
	gi, ge, err := bleParseHello(unhex(t, goldHello), idR)
	if err != nil || !bytes.Equal(gi, idI) || !bytes.Equal(ge, ephI) {
		t.Fatalf("Swift HELLO rejected: %v", err)
	}
	// the app's REPLY verifies
	got, err := bleParseReply(unhex(t, goldReply), idR, idI, ephI)
	if err != nil || !bytes.Equal(got, ephR) {
		t.Fatalf("Swift REPLY rejected: %v", err)
	}
	// our HELLO has the same layout and verifies under the same rule
	ski, _, _, _ := goldKeys(t)
	h := bleHello(ski, ephI, idR)
	if len(h) != bleHelloLen || !bytes.Equal(h[:65], unhex(t, goldHello)[:65]) {
		t.Fatal("our HELLO differs in the fixed part")
	}
	if _, _, err := bleParseHello(h, idR); err != nil {
		t.Fatal(err)
	}
	// a HELLO signed for another responder is refused
	if _, _, err := bleParseHello(h, idI); err == nil {
		t.Fatal("HELLO accepted for the wrong responder")
	}
	_ = skr
}

func TestBLEGoldenRecordsFromSwift(t *testing.T) {
	idI, idR, ephI, ephR := unhex(t, goldIdI), unhex(t, goldIdR), unhex(t, goldEphI), unhex(t, goldEphR)
	_, _, ei, er := goldKeys(t)
	ci, err := newBLECrypto(true, ei, ephR, idI, ephI, idR, ephR)
	if err != nil {
		t.Fatal(err)
	}
	cr, _ := newBLECrypto(false, er, ephI, idI, ephI, idR, ephR)
	// our seal of the same plaintext is byte-identical to the app's frame (counter 0, then 1)
	f1, _ := ci.seal([]byte(goldP1))
	if hex.EncodeToString(f1) != goldF1 {
		t.Fatalf("frame 1 differs from Swift:\n got %x\nwant %s", f1, goldF1)
	}
	f2, _ := ci.seal([]byte(goldAck))
	if hex.EncodeToString(f2) != goldF2 {
		t.Fatalf("frame 2 differs from Swift:\n got %x", f2)
	}
	// we open the app's frames (responder side) and the app's responder-to-initiator frame
	for i, f := range []string{goldF1, goldF2} {
		p, err := cr.open(unhex(t, f)[2:])
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if want := []string{goldP1, goldAck}[i]; string(p) != want {
			t.Fatalf("frame %d: %q", i, p)
		}
	}
	if _, err := cr.open(unhex(t, goldF1)[2:]); err == nil {
		t.Fatal("replayed frame accepted")
	}
	p, err := ci.open(unhex(t, goldG1)[2:])
	if err != nil || string(p) != `{"t":"ack","id":"ee"}` {
		t.Fatalf("responder frame: %q %v", p, err)
	}
	// the app's chat JSON parses
	if c, ok := bleParseChat([]byte(goldP1)); !ok || c.T != "msg" || c.Text != "hi" || c.TS != 1700000000000 || len(c.ID) != 64 {
		t.Fatalf("chat payload: %+v", c)
	}
}

func TestBLEGoldenProofFromSwift(t *testing.T) {
	idR := unhex(t, goldIdR)
	nonce := bytes.Repeat([]byte{9}, 32)
	if !bleVerifyProof(unhex(t, goldProof), nonce, idR) {
		t.Fatal("Swift proof rejected")
	}
	if bleVerifyProof(unhex(t, goldProof), bytes.Repeat([]byte{8}, 32), idR) {
		t.Fatal("proof accepted for another nonce")
	}
}

func TestBLEAssemblerChunking(t *testing.T) {
	var asm bleAssembler
	f := unhex(t, goldF1)
	var got [][]byte
	for _, ch := range bleChunks(f, 20) { // the smallest packet a link may use
		got = append(got, asm.feed(ch, 0, false)...)
	}
	if len(got) != 1 || !bytes.Equal(got[0], f[2:]) {
		t.Fatalf("reassembly: %d frames", len(got))
	}
	// a lost middle piece costs that frame and a neighbour; a later frame comes through whole
	asm = bleAssembler{}
	idI, idR, ephI, ephR := unhex(t, goldIdI), unhex(t, goldIdR), unhex(t, goldEphI), unhex(t, goldEphR)
	_, _, ei, _ := goldKeys(t)
	c, _ := newBLECrypto(true, ei, ephR, idI, ephI, idR, ephR)
	var frames [][]byte
	for i := 0; i < 6; i++ {
		fr, _ := c.seal([]byte(goldP1))
		frames = append(frames, fr)
	}
	var out [][]byte
	for i, fr := range frames {
		for j, ch := range bleChunks(fr, 20) {
			if i == 1 && j == 2 {
				continue // the lost piece
			}
			out = append(out, asm.feed(ch, 0, false)...)
		}
	}
	if len(out) == 0 || !bytes.Equal(out[len(out)-1], frames[5][2:]) {
		t.Fatalf("no recovery after a lost piece (%d frames, %d discarded)", len(out), asm.Discarded)
	}
}
