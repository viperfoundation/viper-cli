/-!
# viper-cli protocol logic — a small formal MODEL (core Lean, no Mathlib, no imports)

This is a symbolic model of what `main.go` does with keys and messages. It is NOT a proof that X25519 or AES-GCM is
secure: "sealed" is an abstract value that, by the model's definition, opens only with a key of the pair that sealed it
(ECDH(a, B) = ECDH(b, A)) and only if the AEAD tag matches. What the theorems buy: the CLI's *logic* around the crypto
(who can open what, what the relay sees, what /history shows) is stated once, and every theorem names the Go test that
checks the same rule on the real code (`main_test.go`, `client_test.go`).

Standalone file on purpose: the cs-warrior plugin `crypto-protocol` compiles it alone with `lean`.
-/
namespace ViperCli

/-- An identity is one key pair. The public key is a function of the private one (Go: `privKey.Public()`), so the
model keeps only the pair's id; two identities are equal iff their keys are. -/
structure Identity where
  id : Nat
deriving DecidableEq, Repr

/-! ## Identity on disk (Go: `loadOrGenerateClientKeys`) -/

/-- What `client_private.key` holds at start-up. -/
inductive Disk where
  | missing
  | corrupt
  | ok (k : Identity)

/-- Start-up: a readable key is the identity; otherwise `fresh` becomes the identity and is written to disk. -/
def start (d : Disk) (fresh : Identity) : Identity × Disk :=
  match d with
  | .ok k => (k, .ok k)
  | _ => (fresh, .ok fresh)

/-- Go: `TestKeysGenerateSaveLoad` — the second start loads the identity the first one saved. -/
theorem identity_stable (d : Disk) (f1 f2 : Identity) : (start (start d f1).2 f2).1 = (start d f1).1 := by
  cases d <;> rfl

/-- Does NOT follow: "a damaged key file is an error". It is silently replaced by a new identity
(Go: `TestKeysCorruptFileIsReplaced`, current behaviour). -/
theorem corrupt_key_replaced (fresh : Identity) : start .corrupt fresh = (fresh, .ok fresh) := rfl

/-! ## Sealing (Go: `encryptMessage` / `decryptMessage`, key = SHA-256(X25519(mine, theirs))) -/

/-- The ECDH key is shared by the unordered pair {a, b}. -/
def samePair (a b c d : Identity) : Bool := (a == c && b == d) || (a == d && b == c)

/-- A sealed message: the pair whose key sealed it (not readable from outside), the payload, and the AEAD tag,
which authenticates the payload that was sealed. -/
structure Sealed where
  a : Identity
  b : Identity
  payload : String
  tag : String

def sealFor (sender recipient : Identity) (m : String) : Sealed := ⟨sender, recipient, m, m⟩

/-- `me` opens with its own private key and the peer's public key (Go: `decryptMessage(myPriv, peerPub, …)`). -/
def decrypt (me peer : Identity) (c : Sealed) : Option String :=
  if samePair me peer c.a c.b && c.tag == c.payload then some c.payload else none

/-- Someone on the path changes the payload; the tag stays. -/
def tamper (c : Sealed) (p : String) : Sealed := { c with payload := p }

/-- Go: `TestEncryptDecrypt/recipient_decrypts`, `TestSendMessageWire`. -/
theorem recipient_decrypts (s r : Identity) (m : String) : decrypt r s (sealFor s r m) = some m := by
  simp [decrypt, sealFor, samePair]

/-- Does NOT follow: "only the recipient can read it". The sender's key opens it too — that is how /history shows
your own sent messages (Go: `TestEncryptDecrypt/sender_decrypts_too`, `TestHistoryContent/me_to_peer`). -/
theorem sender_decrypts (s r : Identity) (m : String) : decrypt s r (sealFor s r m) = some m := by
  simp [decrypt, sealFor, samePair]

/-- Go: `TestEncryptDecrypt/third_party_fails`, `TestSendMessageWire` (outsider). -/
theorem outsider_cannot_decrypt (x p s r : Identity) (m : String) (hs : x ≠ s) (hr : x ≠ r) :
    decrypt x p (sealFor s r m) = none := by
  simp [decrypt, sealFor, samePair, hs, hr]

/-- A successful decryption names the pair: if `me` opened it believing it came from `peer`, then {me, peer} is the
pair that sealed it. So a relay that rewrites `From` gets "Decryption failed", not a forged plaintext
(Go: `TestEncryptDecrypt/recipient,_wrong_sender`, `TestTryDecryptMessage/claimed_sender_is_wrong`). -/
theorem decrypt_names_pair (me peer s r : Identity) (m m' : String) (h : decrypt me peer (sealFor s r m) = some m') :
    samePair me peer s r = true := by
  cases hp : samePair me peer s r
  · simp [decrypt, sealFor, hp] at h
  · rfl

/-- Go: `TestEncryptDecrypt/tampered_*`, `TestTryDecryptMessage/tampered`, `TestHistoryContent/tampered_stays_sealed`. -/
theorem tamper_rejected (me peer s r : Identity) (m p : String) (h : p ≠ m) :
    decrypt me peer (tamper (sealFor s r m) p) = none := by
  simp [decrypt, sealFor, tamper, Ne.symm h]

/-! ## What the relay sees (Go: `ChatMessage` on the wire) -/

/-- AES-GCM overhead in bytes (16-byte tag; the 12-byte nonce travels separately). -/
def overhead : Nat := 16

structure Wire where
  src : Identity
  dst : Identity
  ts : Nat
  body : Sealed

def send (s r : Identity) (m : String) (ts : Nat) : Wire := ⟨s, r, ts, sealFor s r m⟩

/-- The relay reads the header and the ciphertext length — never the payload itself. -/
def relayView (w : Wire) : Identity × Identity × Nat × Nat :=
  (w.src, w.dst, w.ts, w.body.payload.length + overhead)

/-- Does NOT follow: "encrypted = the relay learns nothing". Sender, recipient and time travel in clear
(Go: `TestSendMessageWire` header check). -/
theorem relay_sees_metadata (s r : Identity) (m : String) (ts : Nat) :
    (relayView (send s r m ts)).1 = s ∧ (relayView (send s r m ts)).2.1 = r ∧ (relayView (send s r m ts)).2.2.1 = ts :=
  ⟨rfl, rfl, rfl⟩

/-- Does NOT follow: "the size is hidden". Messages of different length look different to the relay
(Go: `TestCiphertextLengthFollowsPlaintext`). -/
theorem size_leaks (s r : Identity) (m1 m2 : String) (ts : Nat) (h : m1.length ≠ m2.length) :
    relayView (send s r m1 ts) ≠ relayView (send s r m2 ts) := by
  intro e
  have := congrArg (fun v => v.2.2.2) e
  simp [relayView, send, sealFor] at this
  exact h this

/-! ## Names are not identities -/

structure Contact where
  name : String
  key : Identity

/-- Does NOT follow: "same name = same person". Two contacts may share a name; a message sealed to one does not open
for the other (the protocol has no names at all: `/msg` takes a public key). -/
theorem same_name_not_same_key :
    ∃ c1 c2 : Contact, ∃ s : Identity, c1.name = c2.name ∧ c1.key ≠ c2.key ∧
      ∀ m, decrypt c2.key s (sealFor s c1.key m) = none :=
  ⟨⟨"alice", ⟨1⟩⟩, ⟨"alice", ⟨2⟩⟩, ⟨3⟩, rfl, by decide, fun m =>
    outsider_cannot_decrypt _ _ _ _ m (by decide) (by decide)⟩

/-! ## /history (Go: `GetMessageHistory` + `historyContent`) -/

/-- Which public key `me` uses to open a stored message: the other side of it. -/
def peerOf (me : Identity) (w : Wire) : Identity := if w.src == me then w.dst else w.src

/-- One line per message the relay returned: the plaintext if it opens, else the raw content. -/
def historyShown (me : Identity) (relayList : List Wire) : List String :=
  relayList.map fun w => (decrypt me (peerOf me w) w.body).getD w.body.payload

/-- /history is NOT a local store: the client fetches the list from the relay and shows every entry, unfiltered.
Does NOT follow: "history is complete" or "history holds only my conversation" — the relay decides
(Go: `TestHistoryContent/foreign_pair_shown_raw`, `TestGetMessageHistory`). -/
theorem history_is_relay_list (me : Identity) (l : List Wire) : (historyShown me l).length = l.length := by
  simp [historyShown]

/-- My own conversation opens in /history from both directions. -/
theorem history_opens_own (me peer : Identity) (m1 m2 : String) (t1 t2 : Nat) (h : me ≠ peer) :
    historyShown me [send peer me m1 t1, send me peer m2 t2] = [m1, m2] := by
  have h' : peer ≠ me := fun e => h e.symm
  simp [historyShown, peerOf, send, decrypt, sealFor, samePair, h, h']

end ViperCli
