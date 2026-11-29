/-!
# viper-cli protocol logic — a small formal MODEL (core Lean, no Mathlib, no imports)

A symbolic model of what `main.go` does with keys and messages. It is NOT a proof that X25519 or AES-GCM is secure.
`Sealed` is opaque: the plaintext sits inside it, and the only functions that read it are `decrypt` (needs a key of the
sealing pair and an intact tag) and the size the relay sees. Every theorem names the Go test that checks the same rule
on the real code (`main_test.go`, `client_test.go`); `proofmap.py` checks every link and runs the same cases through `#eval` (CrossCheck.lean)
and through Go (`TestCrossCheckLean`) and compares the outputs.

## Outside the model (assumed or not covered — read before trusting a theorem)
- Cryptographic assumptions: X25519 is a sound Diffie–Hellman (ECDH(a, B) = ECDH(b, A), infeasible without a or b);
  AES-256-GCM is a secure AEAD; SHA-256 of the shared secret is a usable key. The model takes all of this as given.
- Nonce reuse: the key for a pair is STATIC (SHA-256(X25519(mine, theirs)), main.go `encryptMessage`), so every message
  between the two, in both directions, forever, uses one AES-GCM key with random 96-bit nonces. A repeated nonce breaks
  GCM (keystream + auth key leak); the birthday bound (~2^32 messages per pair) is not modelled.
- No forward secrecy: a leaked Ed25519 seed decrypts all past and future traffic of that identity (no ephemeral keys,
  no ratchet). Not modelled.
- No associated data: the AEAD binds nothing but the payload — not sender, recipient, direction, time or message id
  (main.go: `aesgcm.Seal(nil, nonce, plaintext, nil)`). The model is faithful to that; the theorems `reflection`,
  `replay_opens`, `ts_not_authenticated` state the consequences.
- Side channels, key storage on disk beyond the 0600 mode, the relay's own logic, TL framing: not modelled.

Go tests outside the model (proofmap reads this list; each line says why no theorem covers it):
- `TestParseCommand` — the terminal input grammar (/msg, /history, exit), not protocol logic.
- `TestEncryptFreshNonce` — nonces are not modelled (see nonce reuse above).
- `TestX25519FromPublicMatchesFromPrivate` — the X25519 assumption itself (the model takes ECDH as given).
- `TestChatMessageTLRoundTrip` — TL framing.
- `TestStoredMessageJSON` — the relay's /history JSON format.
- `TestOnline` — /online <key>: presence query and its screen line; presence is not modelled.
- `TestPresenceUpdatePush` — a pushed presence update is shown and acknowledged; presence is not modelled.
- `TestRegisterWithServer` — /register answers (accepted, refused, one client per IP): relay policy, not modelled.
- `TestDisconnect` — connection teardown.
- `TestPing` — transport keepalive.
- `TestFindServerAddressBadKey` — DHT lookup input check; the network is not modelled.
- `TestInitializeDHTClientConfigErrors` — config file loading.
- `TestShippedConfigHasDHTNodes` — the shipped TON network config.
- `TestPrintedPublicKeyRoundTrips` — hex encoding of the printed key.
- `TestHistoryShortSenderDoesNotPanic` — screen formatting of /history (regression for a crash).
- `TestRegisterTLTwiceDoesNotPanic` — TL registration once per process (regression for a crash).
- `TestScenarioSavedMessages` — end-to-end user scenario on the in-memory relay (composition of modelled rules).
- `TestScenarioOfflineRecipient` — store-and-forward is behaviour of the test relay, not of the client.
- `TestScenarioTypos` — terminal input grammar, end to end.
- `TestScenarioLogout` — connection teardown, end to end.
- `TestScenarioLongHistory` — /history answer buffer sizing.
- `TestResolveRelayAddr` — relay address choice at start (-addr, DHT, fallback); network, not modelled.
- `TestReconnectAddr` — reconnect address choice; network, not modelled.
- `TestNewClientRelayRejectsBadRelayKey` — command-line input check.
- `TestBotsTalk` — bot mode: the model call around send/receive; the model is outside the protocol.
- `TestBotOnlyTalksToPeer` — bot mode filter (-to).
- `TestBotHarmonyFinalChannel` — bot mode: parsing the model server's answer.
- `TestBotErrors` — bot mode: persona file and model server errors.
- `TestScenarioBackupRestoreIdentity` — key file copied to another directory; composition of identity rules.
- `TestScenarioUnicodeAndLongText` — text encoding end to end (the model treats text as opaque).
- `TestScenarioTextLooksLikeWireFormat` — text that looks like the wire format; parsing, end to end.
- `TestScenarioOfflineMessagesInOrder` — store-and-forward order is behaviour of the test relay.
- `TestScenarioRelayShutdownNotice` — relay control message.
- `TestScenarioReconnectAfterRelayRestart` — re-registration after a relay restart.
- `TestScenarioWrongRelayKey` — command-line input check, end to end.
- `TestScenarioSelfAndFriendInterleaved` — which pair /history asks for; the relay's selection.
- `TestUseTUI` — mode selection (terminal vs pipe vs -plain vs -bot): user interface, not protocol logic.
- `TestStoreSaveLoadPerms` — the TUI's local chat file (JSON, 0600): local storage, not modelled.
- `TestStoreBrokenFileMovedAside` — a damaged chat file is kept aside: local storage, not modelled.
- `TestTUISavedMessagesPinned` — chat list order on screen.
- `TestTUINewChat` — the New Chat window (key check reuses hexToPublicKey/ed25519PublicKeyToX25519).
- `TestTUISendStates` — delivery marks on screen (pending/sent/failed) from the relay's answer.
- `TestTUIOfflineSendFails` — screen state when not connected.
- `TestTUIIncomingUnread` — unread counts and auto-created chats on screen.
- `TestTUIOverlays` — profile, copy, help and key handling on screen.
- `TestTUIPresenceAndRelayStatus` — relay status and online dot on screen.
- `TestTUIPresenceSubscribe` — when the TUI subscribes to presence; the relay's presence logic is not modelled.
- `TestTUIViewFitsTerminal` — screen geometry.
- `TestTUIOpenChatShowsStoredMessages` — the local chat file shown after a restart: local storage, not modelled.

Standalone file on purpose: the cs-warrior plugin `crypto-protocol` compiles it alone with `lean`.
-/
namespace ViperCli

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

/-- Go: `TestKeysGenerateSaveLoad`, `TestSaveKeysAndLoadKey` — the second start loads the identity the first one saved. -/
theorem identity_stable (d : Disk) (f1 f2 : Identity) : (start (start d f1).2 f2).1 = (start d f1).1 := by
  cases d <;> rfl

/-- Does NOT follow: "a damaged key file is an error". It is silently replaced by a new identity
(Go: `TestKeysCorruptFileIsReplaced`, current behaviour). -/
theorem corrupt_key_replaced (fresh : Identity) : start .corrupt fresh = (fresh, .ok fresh) := rfl

/-- Temp mode (`-temp`): a fresh identity for this run only, the disk stays as it was. -/
def startTemp (d : Disk) (fresh : Identity) : Identity × Disk := (fresh, d)

/-- Go: `TestKeysTempModeWritesNothing`, `TestStoreTempWritesNothing` (the TUI chat store with -temp). -/
theorem temp_writes_nothing (d : Disk) (fresh : Identity) : (startTemp d fresh).2 = d := rfl

/-! ## Sealing (Go: `encryptMessage` / `decryptMessage`, key = SHA-256(X25519(mine, theirs)), no AAD) -/

/-- The ECDH key is shared by the UNORDERED pair {a, b}: it carries no direction. -/
def samePair (a b c d : Identity) : Bool := (a == c && b == d) || (a == d && b == c)

/-- Opaque sealed message: the pair whose key sealed it, the plaintext inside, and whether the ciphertext is still the
one that was sealed (AEAD tag check). Nothing outside `decrypt` and `wireSize` reads `plain`. -/
structure Sealed where
  a : Identity
  b : Identity
  plain : String
  intact : Bool

def sealFor (sender recipient : Identity) (m : String) : Sealed := ⟨sender, recipient, m, true⟩

/-- `me` opens with its own private key and the peer's public key (Go: `decryptMessage(myPriv, peerPub, …)`). -/
def decrypt (me peer : Identity) (c : Sealed) : Option String :=
  if samePair me peer c.a c.b && c.intact then some c.plain else none

/-- Someone on the path changes ciphertext bytes; the tag no longer matches. -/
def tamper (c : Sealed) : Sealed := { c with intact := false }

/-- AES-GCM overhead in bytes (16-byte tag; the 12-byte nonce travels separately). -/
def overhead : Nat := 16

/-- Ciphertext length in bytes: Go encrypts `[]byte(message)`, i.e. UTF-8 bytes, not code points. -/
def wireSize (c : Sealed) : Nat := c.plain.utf8ByteSize + overhead

/-- Go: `TestEncryptDecrypt/recipient_decrypts`, `TestSendMessageWire`. -/
theorem recipient_decrypts (s r : Identity) (m : String) : decrypt r s (sealFor s r m) = some m := by
  simp [decrypt, sealFor, samePair]

/-- Does NOT follow: "only the recipient can read it". The sender's key opens it too — that is how /history shows
your own sent messages (Go: `TestEncryptDecrypt/sender_decrypts_too`, `TestHistoryContent/me_to_peer`). -/
theorem sender_decrypts (s r : Identity) (m : String) : decrypt s r (sealFor s r m) = some m := by
  simp [decrypt, sealFor, samePair]

/-- Go: `TestEncryptDecrypt/third_party_fails`, `TestSendMessageWire` (outsider), `TestScenarioOutsiderCannotRead`, `TestScenarioThreeUsers`. -/
theorem outsider_cannot_decrypt (x p s r : Identity) (m : String) (hs : x ≠ s) (hr : x ≠ r) :
    decrypt x p (sealFor s r m) = none := by
  simp [decrypt, sealFor, samePair, hs, hr]

/-- A successful decryption names the PAIR — not the direction: {me, peer} = {s, r}, but which of the two sent it is
not authenticated (see `reflection`). A relay that puts a third party into `From` gets "Decryption failed"
(Go: `TestEncryptDecrypt/recipient,_wrong_sender`, `TestTryDecryptMessage/claimed_sender_is_wrong`). -/
theorem decrypt_names_pair (me peer s r : Identity) (m m' : String) (h : decrypt me peer (sealFor s r m) = some m') :
    samePair me peer s r = true := by
  cases hp : samePair me peer s r
  · simp [decrypt, sealFor, hp] at h
  · rfl

/-- Go: `TestEncryptDecrypt/tampered_ciphertext`, `TestEncryptDecrypt/tampered_tag`, `TestEncryptDecrypt/tampered_nonce`, `TestTryDecryptMessage/tampered`, `TestHistoryContent/tampered_stays_sealed`. -/
theorem tamper_rejected (me peer s r : Identity) (m : String) : decrypt me peer (tamper (sealFor s r m)) = none := by
  simp [decrypt, sealFor, tamper]

/-! ## What the relay sees (Go: `ChatMessage` on the wire) -/

structure Wire where
  src : Identity
  dst : Identity
  ts : Nat
  body : Sealed

def send (s r : Identity) (m : String) (ts : Nat) : Wire := ⟨s, r, ts, sealFor s r m⟩

/-- The relay reads the header and the ciphertext length. -/
def relayView (w : Wire) : Identity × Identity × Nat × Nat := (w.src, w.dst, w.ts, wireSize w.body)

/-- `/msg <key> <text>`: the key is parsed first (hex, 32 bytes, on the curve); `none` = not a valid key. -/
def sendTo (r : Option Identity) (s : Identity) (m : String) (ts : Nat) : List Wire :=
  match r with
  | none => []
  | some r => [send s r m ts]

/-- An invalid key sends nothing at all. Go: `TestSendMessageBadKeySendsNothing`, `TestHexToPublicKey`, `TestX25519FromBadPublicKey`. -/
theorem invalid_key_sends_nothing (s : Identity) (m : String) (ts : Nat) : sendTo none s m ts = [] := rfl

/-- A valid key sends exactly one message, to that key. Go: `TestSendMessageWire`. -/
theorem valid_key_sends_one (s r : Identity) (m : String) (ts : Nat) : sendTo (some r) s m ts = [send s r m ts] := rfl

/-- The relay learns nothing about the content beyond its UTF-8 size: equal-size messages look identical to it
(this replaces the earlier "relay can't read payload" comment with a statement). Go: `TestCiphertextLengthFollowsPlaintext` (wire size = UTF-8 bytes + 16). -/
theorem relay_view_only_size (s r : Identity) (m1 m2 : String) (ts : Nat) (h : m1.utf8ByteSize = m2.utf8ByteSize) :
    relayView (send s r m1 ts) = relayView (send s r m2 ts) := by
  simp [relayView, send, sealFor, wireSize, h]

/-- Does NOT follow: "encrypted = the relay learns nothing". Sender, recipient and time travel in clear
(Go: `TestSendMessageWire` header check). -/
theorem relay_sees_metadata (s r : Identity) (m : String) (ts : Nat) :
    (relayView (send s r m ts)).1 = s ∧ (relayView (send s r m ts)).2.1 = r ∧ (relayView (send s r m ts)).2.2.1 = ts :=
  ⟨rfl, rfl, rfl⟩

/-- Does NOT follow: "the size is hidden". Messages of different UTF-8 size look different to the relay
(Go: `TestCiphertextLengthFollowsPlaintext`, incl. "é" = 2 bytes). -/
theorem size_leaks (s r : Identity) (m1 m2 : String) (ts : Nat) (h : m1.utf8ByteSize ≠ m2.utf8ByteSize) :
    relayView (send s r m1 ts) ≠ relayView (send s r m2 ts) := by
  intro e
  have := congrArg (fun v => v.2.2.2) e
  simp [relayView, send, sealFor, wireSize] at this
  exact h this

/-- Size is bytes, not characters: "é" is one character and two bytes. Go: `TestCiphertextLengthFollowsPlaintext` ("é" → 18). -/
theorem size_is_utf8_bytes : wireSize (sealFor ⟨1⟩ ⟨2⟩ "é") = 18 ∧ "é".length = 1 := by decide

/-! ## Receiving (Go: `handleQuery` → `tryDecryptMessage(content, From)`) -/

/-- What the client shows for an incoming message: claimed sender + plaintext, if it opens with ECDH(me, From). -/
def receive (me : Identity) (w : Wire) : Option (Identity × String) := (decrypt me w.src w.body).map (w.src, ·)

/-- Go: `TestSendMessageWire`, `TestHandleQuery`, `TestIncomingMessageOnScreen/from_peer`, `TestScenarioTwoUsersChat`. -/
theorem receive_honest (s r : Identity) (m : String) (ts : Nat) : receive r (send s r m ts) = some (s, m) := by
  simp [receive, recipient_decrypts, send]

/-- ATTACK (does not follow: "a message that opens as from B was written by B"). The relay takes MY message to B,
swaps From/To and delivers it back to me: it opens, shown as a message FROM B with my own words. Cause: one key per
unordered pair and no direction in the AEAD (no AAD, no per-direction keys).
Go: `TestVulnReflection` (expected-vuln: passes while the weakness exists). -/
def reflect (w : Wire) : Wire := { w with src := w.dst, dst := w.src }

/-- Go: `TestVulnReflection` (expected-vuln). -/
theorem reflection (me b : Identity) (m : String) (ts : Nat) : receive me (reflect (send me b m ts)) = some (b, m) := by
  simp [receive, reflect, send, decrypt, sealFor, samePair]

/-- ATTACK: replay. The same wire message delivered again opens again — the client keeps no seen-set of message ids
or nonces. Go: `TestVulnReplay`. -/
theorem replay_opens (s r : Identity) (m : String) (ts : Nat) :
    [send s r m ts, send s r m ts].map (receive r) = [some (s, m), some (s, m)] := by
  simp [receive_honest]

/-- ATTACK: the timestamp is not authenticated. The relay may set any time; the message still opens (and /history
prints the relay's time). Go: `TestVulnTimestampNotAuthenticated`. -/
theorem ts_not_authenticated (s r : Identity) (m : String) (ts ts' : Nat) :
    receive r { send s r m ts with ts := ts' } = some (s, m) := by
  simp [receive, send, decrypt, sealFor, samePair]

/-! ## Names are not identities -/

structure Contact where
  name : String
  key : Identity

/-- Does NOT follow: "same name = same person". Two contacts may share a name; a message sealed to one does not open
for the other (the protocol has no names at all: `/msg` takes a public key). Go: `TestEncryptDecrypt/third_party_fails`. -/
theorem same_name_not_same_key :
    ∃ c1 c2 : Contact, ∃ s : Identity, c1.name = c2.name ∧ c1.key ≠ c2.key ∧
      ∀ m, decrypt c2.key s (sealFor s c1.key m) = none :=
  ⟨⟨"alice", ⟨1⟩⟩, ⟨"alice", ⟨2⟩⟩, ⟨3⟩, rfl, by decide, fun m =>
    outsider_cannot_decrypt _ _ _ _ m (by decide) (by decide)⟩

/-! ## /history (Go: `GetMessageHistory` + `historyContent`) -/

/-- One /history line: the plaintext, or the raw sealed content (which carries no plaintext — only its size here). -/
inductive Shown where
  | plain (s : String)
  | raw (bytes : Nat)
deriving DecidableEq, Repr

/-- Which public key `me` uses to open a stored message: the other side of it. -/
def peerOf (me : Identity) (w : Wire) : Identity := if w.src == me then w.dst else w.src

def showOne (me : Identity) (w : Wire) : Shown :=
  match decrypt me (peerOf me w) w.body with
  | some p => .plain p
  | none => .raw (wireSize w.body)

/-- One line per message the relay returned. -/
def historyShown (me : Identity) (relayList : List Wire) : List Shown := relayList.map (showOne me)

/-- /history is NOT a local store: the client fetches the list from the relay and shows every entry, unfiltered.
Does NOT follow: "history is complete" or "history holds only my conversation" — the relay decides
(Go: `TestHistoryContent/foreign_pair_shown_raw`, `TestGetMessageHistory`). -/
theorem history_is_relay_list (me : Identity) (l : List Wire) : (historyShown me l).length = l.length := by
  simp [historyShown]

/-- A foreign pair's message is shown, but raw: its plaintext does not reach me
(Go: `TestHistoryContent/foreign_pair_shown_raw`). -/
theorem history_foreign_raw (me s r : Identity) (m : String) (ts : Nat) (hs : me ≠ s) (hr : me ≠ r) :
    showOne me (send s r m ts) = .raw (wireSize (sealFor s r m)) := by
  have h : decrypt me (peerOf me (send s r m ts)) (send s r m ts).body = none :=
    outsider_cannot_decrypt _ _ _ _ _ hs hr
  simp only [showOne, h]
  rfl

/-- My own conversation opens in /history from both directions
(Go: `TestHistoryContent/peer_to_me`, `TestHistoryContent/me_to_peer`, `TestHistoryOnScreen`, `TestScenarioTwoUsersChat`). -/
theorem history_opens_own (me peer : Identity) (m1 m2 : String) (t1 t2 : Nat) (h : me ≠ peer) :
    historyShown me [send peer me m1 t1, send me peer m2 t2] = [.plain m1, .plain m2] := by
  have h' : peer ≠ me := fun e => h e.symm
  simp [historyShown, showOne, peerOf, send, decrypt, sealFor, samePair, h']

end ViperCli
