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
- Record formats (record.go, ported from the app). `sealFor` is v1, the default send format: one static key per
  unordered pair, no AAD. `sealFS` is v3 (`-enc v3`, chat bodies only) at the level this model can state it: who can
  open it (only the recipient; the sender's key cannot, so it does not reflect). v2 is not modelled: the CLI never
  sends it (the app uses it for reactions/contact names, which the CLI does not have); it opens like v1 for both sides
  (decryptMessageV2 tries the send key too), so it reflects — Go `TestRecordCompat` checks that byte-level fact.
  Key schedules (HKDF, per-message record keys, ephemeral keys), the byte formats and app compatibility are Go-only:
  `TestRecordGoldenVectors`, `TestRecordCompat`, `TestRecordMarkerCollisionFallsThrough`.
- Nonce reuse: v1 uses ONE AES-GCM key per pair, both directions, forever, with random 96-bit nonces; the birthday
  bound (~2^32 messages per pair) is not modelled. v2/v3 derive a fresh key per message from a 24-byte salt.
- Forward secrecy: v1 has none. v3 has the sender half only (a leaked sender key no longer opens what it sent);
  a leaked RECIPIENT key still opens everything sent to it. Neither is modelled beyond `sender_cannot_reopen_v3`.
- No associated data over the header: no format binds sender, recipient, time or message id into the AEAD (v2/v3
  bind a constant domain tag only). `ts_not_authenticated` holds for every format.
- Replay: the seen-set (`inbox`, Go `seen.go`) is modelled without its bounds; the time window and the size cap
  (a replay older than 30 days or pushed out by 5000 newer ids opens again) are not.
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
- `TestTUIIncomingUnread` — unread counts and auto-created chats on screen.
- `TestTUIOverlays` — profile, copy, help and key handling on screen.
- `TestTUIPresenceAndRelayStatus` — relay status and online dot on screen.
- `TestTUIPresenceSubscribe` — when the TUI subscribes to presence; the relay's presence logic is not modelled.
- `TestTUIViewFitsTerminal` — screen geometry.
- `TestTUIOpenChatShowsStoredMessages` — the local chat file shown after a restart: local storage, not modelled.
- `TestRecordGoldenVectors` — byte formats and key schedules: CLI and app seal byte-identical boxes (pinned vectors).
- `TestRecordMarkerCollisionFallsThrough` — a v1 box starting with a marker byte still opens: byte format.
- `TestEncFlag` — command-line input check (-enc v1|v3).
- `TestHistoryLabelsDuplicates` — screen label for a relay list with the same id twice; the relay's selection.
- `TestHP01Codec` — command handling / user interface, not modelled.
- `TestHandleQueryOffer` — P2P signalling: not modelled.
- `TestHandleQueryRestartDeclined` — command handling / user interface, not modelled.
- `TestLastPeerTracksSendAndReceive` — command handling / user interface, not modelled.
- `TestLoadWalletConfig` — TON wallet command: a separate chain, not the relay protocol.
- `TestP2PAllowlist` — P2P signalling: not modelled.
- `TestP2PCandidates` — P2P signalling: not modelled.
- `TestP2PCommandSignalling` — P2P signalling: not modelled.
- `TestP2PSchemasEqualApp` — P2P signalling: not modelled.
- `TestParseWalletArgs` — TON wallet command: a separate chain, not the relay protocol.
- `TestReflexQuery` — command handling / user interface, not modelled.
- `TestReflexQueryRejectsOtherSourceAndGarbage` — command handling / user interface, not modelled.
- `TestRegistryListsEveryCommand` — command handling / user interface, not modelled.
- `TestStoreLoadsOldFormat` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIPaletteFilters` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIProfileShowsWalletAddress` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIRenderWalletAndPalette` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIWalletActivateAndInlineError` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIWalletSendInChatNeverReachesRelay` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIWalletSendInSavedMessagesNeedsKey` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestTUIWalletWindowNeedsConfirm` — TUI screen / local chat file: user interface and local storage, not modelled.
- `TestUnknownCommandUnchanged` — command handling / user interface, not modelled.
- `TestWalletActivate` — TON wallet command: a separate chain, not the relay protocol.
- `TestWalletAddressMatchesTonutilsAndPin` — TON wallet command: a separate chain, not the relay protocol.
- `TestWalletSendIsInternalAndUsesLastPeer` — TON wallet command: a separate chain, not the relay protocol.
- `TestWalletSendRefusedSendsNothing` — TON wallet command: a separate chain, not the relay protocol.
- `TestWalletShowsAddressAndBalance` — TON wallet command: a separate chain, not the relay protocol.
- `TestBubbleGroupOneFooter` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestBubbleLongMessageWraps` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestBubbleOwnRightPeerLeft` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestBubbleScrollBottomShowsLatest` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestChatMessageIDMatchesApp` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestColdStartFirstMessageDeliveredOnce` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestControlMessagesAreNotChatLines` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestDeliverChatPrintsNothingForControl` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestDeliveredOnlyAfterRelayConfirms` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestDeliveryPollParksThenRepollsOnReconnect` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestInputLeftGoesToChats` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestLookupUsernameAgainstRelay` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestParsePeerRef` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestPermanentErrorMarksNotSentAtOnce` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestPrefixedEncryptedContentDecrypts` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestQueuedMessageDeliveredAfterReconnect` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestReadReceiptMarksOwnMessages` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestRecoveryReconnectsAtOnceWhenPeerCloses` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestRecoveryRegisterRetriesThenSucceeds` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestResendKeepsMessageIDAndShowsOnce` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestRetrySameIDShownOnce` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestSentContentCarriesAppVersionPrefix` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestStoreLoadsBothBranchesFormats` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestStoreOldFileKeepsContactsAndAutoFlag` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUIContactToggle` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUICtrlNInChatNamesThePeer` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUINewChatUsername` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUIOfflineSendQueues` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUIP2PRefusedStaysOff` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUIP2PToggle` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestTUIWalletShowsTheirAddress` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).
- `TestWireMatchesApp` — main/tui-next merge: UI, delivery state, wire format vs the app, or local storage; no theorem needed (checked by the Go test itself).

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
  /-- v3: sealed with an ephemeral key to `b`; only `b`, opening it as from `a`, can derive the key. -/
  fs : Bool

/-- v1, the default send format. -/
def sealFor (sender recipient : Identity) (m : String) : Sealed := ⟨sender, recipient, m, true, false⟩

/-- v3 (`-enc v3`, Go `encryptMessageV3`). -/
def sealFS (sender recipient : Identity) (m : String) : Sealed := ⟨sender, recipient, m, true, true⟩

/-- `me` opens with its own private key and the peer's public key (Go: `decryptMessage(myPriv, peerPub, …)`).
v1: any key of the unordered pair. v3: DH2 needs the recipient's private key and the HKDF info is ordered
sender|recipient, so only (me, peer) = (recipient, sender) opens it. -/
def decrypt (me peer : Identity) (c : Sealed) : Option String :=
  if (if c.fs then me == c.b && peer == c.a else samePair me peer c.a c.b) && c.intact then some c.plain else none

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

/-- Go: `TestEncryptDecryptV3/recipient_opens`, `TestRecordCompat/v3/cli_seals,_app_opens`, `TestRecordCompat/v3/app_seals,_cli_opens`. -/
theorem recipient_decrypts_v3 (s r : Identity) (m : String) : decrypt r s (sealFS s r m) = some m := by
  simp [decrypt, sealFS]

/-- v3 is not reopenable by its sender (the ephemeral key is wiped): the sender half of forward secrecy.
Go: `TestEncryptDecryptV3/sender_cannot_reopen`. -/
theorem sender_cannot_reopen_v3 (s r : Identity) (m : String) (h : s ≠ r) : decrypt s r (sealFS s r m) = none := by
  simp [decrypt, sealFS, h]

/-- A note to self stays reopenable under v3 (sender = recipient). Go: `TestEncryptDecryptV3/note_to_self`. -/
theorem note_to_self_v3 (s : Identity) (m : String) : decrypt s s (sealFS s s m) = some m := by
  simp [decrypt, sealFS]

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
v3 sending fixes it (`reflection_rejected_v3`); v1 does not (`reflection`). -/
def reflect (w : Wire) : Wire := { w with src := w.dst, dst := w.src }

/-- Still true for v1, the default send format. Go: `TestReflection/v1_still_opens`. -/
theorem reflection (me b : Identity) (m : String) (ts : Nat) : receive me (reflect (send me b m ts)) = some (b, m) := by
  simp [receive, reflect, send, decrypt, sealFor, samePair]

/-- The same attack on a v3 message: rejected. Go: `TestReflection/v3_rejected`. -/
theorem reflection_rejected_v3 (me b : Identity) (m : String) (ts : Nat) (h : me ≠ b) :
    receive me (reflect ⟨me, b, ts, sealFS me b m⟩) = none := by
  simp [receive, reflect, decrypt, sealFS, h]

/-- The record layer alone still opens a replayed copy: no format carries a per-message freshness check.
Go: `TestReplay/record_layer_still_opens`. -/
theorem replay_opens (s r : Identity) (m : String) (ts : Nat) :
    [send s r m ts, send s r m ts].map (receive r) = [some (s, m), some (s, m)] := by
  simp [receive_honest]

/-- What the client shows for a sequence of deliveries `(message id, wire)` (Go: `handleQuery` + `seenSet`):
a (sender, id) already shown is dropped; an id is recorded only after its message opened. -/
def inbox (me : Identity) : List (Identity × Nat) → List (Nat × Wire) → List (Identity × String)
  | _, [] => []
  | seen, (id, w) :: rest =>
    if (w.src, id) ∈ seen then inbox me seen rest
    else match receive me w with
      | some x => x :: inbox me ((w.src, id) :: seen) rest
      | none => inbox me seen rest

/-- Replay rejected: the same delivery twice is shown once. Go: `TestReplay/shown_once`, `TestSeenSet/replay_after_restart`. -/
theorem replay_rejected (s r : Identity) (m : String) (ts id : Nat) :
    inbox r [] [(id, send s r m ts), (id, send s r m ts)] = [(s, m)] := by
  simp [inbox, receive_honest]

/-- A copy that does not open, sent first under the real (sender, id), does not block the real message
(the relay knows every id). Go: `TestReplay/forged_copy_does_not_block`. -/
theorem forged_copy_does_not_block (s r : Identity) (m : String) (ts id : Nat) :
    inbox r [] [(id, { send s r m ts with body := tamper (sealFor s r m) }), (id, send s r m ts)] = [(s, m)] := by
  simp [inbox, receive, decrypt, tamper, sealFor, send, samePair]

/-- ATTACK: the timestamp is not authenticated. The relay may set any time; the message still opens (and /history
prints the relay's time). Still open in every format: needs time and id in the AAD, an app-side change first.
Go: `TestVulnTimestampNotAuthenticated` (expected-vuln). -/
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

/-- My own v3 message to someone else does not open in /history: its plaintext does not come back (Go prints a label).
Go: `TestEncryptDecryptV3/own_v3_in_history_is_labelled`. -/
theorem history_own_v3_sealed (me peer : Identity) (m : String) (h : me ≠ peer) :
    decrypt me (peerOf me ⟨me, peer, 0, sealFS me peer m⟩) (sealFS me peer m) = none := by
  simp [peerOf, decrypt, sealFS, h]

/-- My own conversation opens in /history from both directions
(Go: `TestHistoryContent/peer_to_me`, `TestHistoryContent/me_to_peer`, `TestHistoryOnScreen`, `TestScenarioTwoUsersChat`). -/
theorem history_opens_own (me peer : Identity) (m1 m2 : String) (t1 t2 : Nat) (h : me ≠ peer) :
    historyShown me [send peer me m1 t1, send me peer m2 t2] = [.plain m1, .plain m2] := by
  have h' : peer ≠ me := fun e => h e.symm
  simp [historyShown, showOne, peerOf, send, decrypt, sealFor, samePair, h']

end ViperCli
