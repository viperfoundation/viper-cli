# viper-cli: protocol findings (2026-11-27, status 2026-12-03)

Found while modelling the client in Lean (`lean/ViperCli/Protocol.lean`) and checked against `main.go`. The wire protocol is
**not changed** here: the iOS/macOS app and the relay must stay compatible. Each finding has a Go test
(`vuln_test.go`): a regression once fixed, an expected-vuln test (passes while the weakness exists) while open.

Threat model: the relay (or anyone on the path who can inject RLDP queries) is NOT trusted with content. E2E encryption is
supposed to hold against it.

Root cause of F1–F3 (v1, still what a contact on an old app build gets): `SHA-256(X25519(mine, theirs))` is one static key per
**unordered** pair, and `aesgcm.Seal(nil, nonce, plaintext, nil)` authenticates nothing but the plaintext.

## Status (2026-12-03, `main`)

| Area | Status |
|---|---|
| Formats read | v1, v2 and v3, always (`record.go`, the app's record layer ported from `viper-private/macos/mobile/tonwhisper.go` at 05c2888). No format is ever dropped from the reader. |
| Format sent | **`-enc auto` (default): v3 to every contact that reads it, v1 to the rest**, chosen per contact (`vcap.go`). `-enc v1` = v1 to everyone, no announce; `-enc v3` = v3 to everyone. Notes to self and own reactions/contact names keep their old schedule. |
| How a contact is upgraded | ONE ordinary v1 message, the announce, before the first ordinary message to a contact: `🔒 Viper: this chat can use stronger encryption (v3). Update Viper to turn it on. v3:<first 16 hex of the sender's key>`. A new client hides it everywhere (live, P2P, `/history`); an old app build shows it once as text. A v3 record that opens also upgrades. |
| Relay cannot forge or reflect it | The announce is inside the v1 AEAD; a contact is pinned only if the hex is **its own** key, so a reflected copy of my announce (my hex) pins nothing. A reflected v3 record does not open (HKDF info is sender\|recipient\|ephemeral). |
| Downgrade | None: a pin never goes back (a later v1 message does not unpin). Pins and the announced set live in the encrypted chats store (F6). |
| Wire and relay | Unchanged: envelope `ENC\|nonce\|ciphertext`, the format is a marker byte inside the ciphertext. No relay change, nothing deployed. |
| App | Same scheme in the app: viper-private `enc-vcap` 71f4b0b, TestFlight build 375 (2026-12-03). The announce text is byte-identical in both codebases. |
| Compatibility proof | Offline against a verbatim copy of the app's functions (`internal/appref`): golden vectors and both directions for v1/v2/v3 (`record_test.go`); the old app code opens the announce as plain text. |
| Key and chats at rest | Encrypted with a password since 2026-12-03 (F6, `vault.go`). |
| Still open | F3 (time and id outside the AEAD), F4 recipient side (needs a ratchet, v4), F7 (`-plain`), and F1/F5 for contacts on old app builds (they get v1). |

| # | Finding | Closed? | Severity | Status | Lean | Go test |
|---|---|---|---|---|---|---|
| F1 | **Reflection.** The relay takes my message to B, swaps `From`/`To` and delivers it back to me. It decrypts and is shown as a message *from B*, in my own words. | ⚠️ **Partly**: closed for v3 contacts; open for v1 (old app builds) | Medium: needs a malicious relay. | **Fixed for every contact that reads v3** (pinned by `-enc auto`, or `-enc v3`): the ephemeral key went to B and the HKDF info is ordered sender\|recipient, so my key cannot open it as from B. **Still open for contacts on old app builds** (they get v1) and for anything already sent in v1, because every format is still read. v2 reflects by the app's design (`decryptMessageV2` tries the send key so own reactions reopen); the CLI never sends v2. Closes completely once the fleet reads v3 and v3 becomes the default. | `reflection` (v1), `reflection_rejected_v3` | `TestReflection/v1_still_opens`, `TestReflection/v3_rejected`, `TestRecordCompat`, `TestVcapReflectedV3DoesNotOpenOrPin`, `TestVcapReflectedOrForeignAnnounceHiddenNotPinned`, `TestVcapV1AfterPinDoesNotUnpin` |
| F2 | **Replay.** The same wire message can be delivered again at any later time; it opened and was shown again. | ✅ **Closed** (client-side, 30-day / 5000-entry window) | Medium: needs a malicious relay; repeats commands or confirmations. | **Fixed client-side, every format**: a persistent seen-set of (sender, message id), `seen_messages.json`, recorded only after the message opened (a forged copy under a real id cannot block it). A repeat is answered like the first delivery (as the app's `firstRelayDelivery` does, so an honest relay stops retrying), not shown, not passed to the bot, and logged. Bounds: 30 days by local receive time, 5000 entries. A replay older than the window, or after the file is deleted, opens again. `/history` labels a repeated id. | `replay_opens` (record layer), `replay_rejected`, `forged_copy_does_not_block` | `TestReplay`, `TestSeenSet` |
| F3 | **Time and id not authenticated.** `Timestamp` and `MessageID` sit outside the AEAD. The relay can set any time, and `/history` prints it. | ❌ **Open** | Low–Medium: misleading order and time in history; it also limits F2's fix to the window. | **Open in every format** (v2/v3 bind only a constant domain tag). Needs time and id in the AAD: a wire change the app has to make first, then the CLI ports it. Still an expected-vuln test. | `ts_not_authenticated` | `TestVulnTimestampNotAuthenticated` |
| F4 | **No forward secrecy.** A leaked `client_private.key` decrypts every stored message of that identity. | ⚠️ **Partly**: sender side closed for v3; recipient side open | High if a key leaks; the relay stores history. | **Half fixed for v3 contacts** (`-enc auto` pins them): the sender's key no longer opens what it sent. A leaked **recipient** key still opens everything sent to it (both DHs are computable from it); closing that needs a ratchet (planned v4, Double Ratchet; post-quantum v5). v1 contacts: none. | `sender_cannot_reopen_v3` | `TestEncryptDecryptV3`, `TestRecordCompat` |
| F5 | **Nonce reuse risk** under one static AES-GCM key per pair with random 96-bit nonces. | ⚠️ **Partly**: closed for v2/v3; open for v1 | Low at chat volume. | **Gone for v2/v3** (one AES key per message from a 24-byte salt). Remains for v1 contacts. | — (not modelled) | — |
| F6 | **Plaintext at rest.** `client_private.key` (the identity and its TON wallet) and `viper_chats.json` (every chat) were plain files, 0600: any process of the same user, a backup or a synced folder could read them. | ✅ **Closed** (seen ids and the log still plaintext) | High: the key is the account and the wallet (mainnet by default since 2026-12-03). | **Fixed 2026-12-03** (`vault.go`): both are encrypted with a password: Argon2id (t=3, 64 MiB, p=4, stored in the header) → XChaCha20-Poly1305 with the header as AAD, atomic writes. Existing plaintext is migrated: encrypted, decrypted back and compared byte for byte, then overwritten with zeros and removed (best effort on SSD/APFS). Wrong password 3× → exit, nothing touched. `/password` re-encrypts both; `-password-file` for scripts (refused if group/world readable). An unreadable `.enc` is an error, never a new identity. **AI chats (2026-12-04):** now in their own `ai_chats.enc`, encrypted with a key derived from the identity key (HKDF-SHA256 of the Ed25519 seed, random salt in the header → XChaCha20-Poly1305, header as AAD, fresh salt and nonce per write), so reading them needs the password (vault) and the identity; a changed or foreign file is renamed `.bad-<time>`, never replaced (`aistore.go`). **Still plaintext:** `seen_messages.json` (ids) and `viper-cli.log` (peer keys, IPs; no message text, no private key). Copies already in backups stay plaintext. | — | `TestVaultRoundtripAndTamper`, `TestMigrationEncryptsVerifiesAndRemovesPlaintext`, `TestMigrationFailureKeepsPlaintext`, `TestWrongPasswordThreeTimesChangesNothing`, `TestBothPlainAndEncExits`, `TestChangePassword`, `TestPasswordFileModeCheck`, `TestAISealRoundtripTamperAndWrongKey`, `TestAIStoreUnreadableFileIsKeptNotReplaced`, `TestAIMigrationFromOldSingleChatIsVerifiedAndIdempotent`, `TestAITempWritesNothing` |
| F7 | **Unencrypted text shown as a message in `-plain`.** A relay can deliver a plaintext body (no `ENC\|`) under any `From`; `-plain` prints it as `Message from <key>`. | ❌ **Open** | Low–Medium: forged text from anyone, `-plain` only. The TUI drops it (only `ENC\|` bodies that open reach a chat), P2P rejects it, the bot ignores it. | **Open.** Fix: drop or clearly label non-`ENC` bodies in `-plain` too. | — | — |

Outside the model (see the Lean header), still worth the founder's attention:
- `/history` and the relay are trusted to return the right list. A relay can drop or reorder entries (Lean `history_is_relay_list`).
- A corrupt plaintext `client_private.key` (a key that was never migrated) silently becomes a new identity (`TestKeysCorruptFileIsReplaced`). With the encrypted key (F6) an unreadable file is an error and nothing is replaced.
- `GetMessageHistory` printed `From[:8]`, so a relay-supplied `From` shorter than 8 characters panicked the client. Fixed: `TestHistoryShortSenderDoesNotPanic`.

## What is left (needs the app first: founder decision)

1. **F1 for good:** stop sending v1 at all once older app builds are gone (v1 stays read-only). Per-contact v3 is done.
2. **F4 and F3 together, v4:** a Double Ratchet (Signal-style) record: first message as v3, the ratchet after the first
   reply; `from_pub ‖ to_pub ‖ timestamp ‖ message_id` in its AAD (closes F3 and makes the F2 window exact). Open
   questions: one account on two devices at once (per-device sessions), session reset after a reinstall. Announced the
   same way as v3. Post-quantum (ML-KEM-768, PQXDH-style) becomes **v5**; its public key is the one thing that wants
   relay storage.
3. **F6 rest:** encrypt `seen_messages.json` with the same vault; trim peer keys and IPs from `viper-cli.log`.
4. **F7:** drop non-`ENC` bodies in `-plain`.

The Lean model (`lean/ViperCli/Protocol.lean`) states v1 and v3 at the level of who can open a message, and the seen-set
without its bounds; key schedules and byte formats are checked in Go only (`lean/PROOFMAP.md`).
