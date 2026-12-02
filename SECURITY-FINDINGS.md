# viper-cli: protocol findings (2026-11-27, status 2026-12-01)

Found while modelling the client in Lean (`lean/ViperCli/Protocol.lean`) and checked against `main.go`. The wire protocol is
**not changed** here: the iOS/macOS app and the relay must stay compatible. Each finding has a Go test
(`vuln_test.go`): a regression once fixed, an expected-vuln test (passes while the weakness exists) while open.

Threat model: the relay (or anyone on the path who can inject RLDP queries) is NOT trusted with content. E2E encryption is
supposed to hold against it.

Root cause of F1–F3 (v1, still the default send format): `SHA-256(X25519(mine, theirs))` is one static key per
**unordered** pair, and `aesgcm.Seal(nil, nonce, plaintext, nil)` authenticates nothing but the plaintext.

## Status (2026-12-01, branch `crypto-v3`)

The CLI now has the app's record layer (`record.go`, ported from `viper-private/macos/mobile/tonwhisper.go` at 05c2888):
it reads v1, v2 and v3 and sends v1 (default) or v3 for chat bodies (`-enc v3`, or `VIPER_MSG_V2=1` as in the app).
Compatibility with the app is proven offline against a verbatim copy of the app's functions (`internal/appref`):
golden vectors and both directions for v1/v2/v3 (`record_test.go`). No wire change: the envelope is still
`ENC|nonce|ciphertext`; the format is a marker byte inside the ciphertext.

| # | Finding | Severity | Status | Lean | Go test |
|---|---|---|---|---|---|
| F1 | **Reflection.** The relay takes my message to B, swaps `From`/`To` and delivers it back to me. It decrypts and is shown as a message *from B*, in my own words. | Medium: needs a malicious relay. | **Fixed for messages I send with `-enc v3`**: the ephemeral key went to B and the HKDF info is ordered sender\|recipient, so my key cannot open it as from B. **Still open under v1** (the default), because every format is still read: anything I sent in v1 can be reflected. v2 reflects by the app's design (`decryptMessageV2` tries the send key so own reactions reopen); the CLI never sends v2. Closes completely once the fleet reads v3 and v3 becomes the default. | `reflection` (v1), `reflection_rejected_v3` | `TestReflection/v1_still_opens`, `TestReflection/v3_rejected`, `TestRecordCompat` |
| F2 | **Replay.** The same wire message can be delivered again at any later time; it opened and was shown again. | Medium: needs a malicious relay; repeats commands or confirmations. | **Fixed client-side, every format**: a persistent seen-set of (sender, message id), `seen_messages.json`, recorded only after the message opened (a forged copy under a real id cannot block it). A repeat is answered like the first delivery (as the app's `firstRelayDelivery` does, so an honest relay stops retrying), not shown, not passed to the bot, and logged. Bounds: 30 days by local receive time, 5000 entries. A replay older than the window, or after the file is deleted, opens again. `/history` labels a repeated id. | `replay_opens` (record layer), `replay_rejected`, `forged_copy_does_not_block` | `TestReplay`, `TestSeenSet` |
| F3 | **Time and id not authenticated.** `Timestamp` and `MessageID` sit outside the AEAD. The relay can set any time, and `/history` prints it. | Low–Medium: misleading order and time in history; it also limits F2's fix to the window. | **Open in every format** (v2/v3 bind only a constant domain tag). Needs time and id in the AAD: a wire change the app has to make first, then the CLI ports it. Still an expected-vuln test. | `ts_not_authenticated` | `TestVulnTimestampNotAuthenticated` |
| F4 | **No forward secrecy.** A leaked `client_private.key` decrypts every stored message of that identity. | High if a key leaks; the relay stores history. | **Half fixed under `-enc v3`**: the sender's key no longer opens what it sent. A leaked **recipient** key still opens everything sent to it (both DHs are computable from it); closing that needs recipient prekeys (X3DH-style), relay storage and app work. v1 (default): none. | `sender_cannot_reopen_v3` | `TestEncryptDecryptV3`, `TestRecordCompat` |
| F5 | **Nonce reuse risk** under one static AES-GCM key per pair with random 96-bit nonces. | Low at chat volume. | **Gone for v2/v3** (one AES key per message from a 24-byte salt). Remains for v1, the default. | — (not modelled) | — |

Outside the model (see the Lean header), still worth the founder's attention:
- `/history` and the relay are trusted to return the right list. A relay can drop or reorder entries (Lean `history_is_relay_list`).
- A corrupt `client_private.key` silently becomes a new identity (`TestKeysCorruptFileIsReplaced`).
- `GetMessageHistory` printed `From[:8]`, so a relay-supplied `From` shorter than 8 characters panicked the client. Fixed: `TestHistoryShortSenderDoesNotPanic`.

## What is left (needs the app first: founder decision)

1. **F3:** put `from_pub ‖ to_pub ‖ timestamp ‖ message_id` into the AAD of a new record version (v4), in the app; the CLI ports it
   the same way v3 was ported (verbatim reference + golden vectors). That also makes the F2 window exact.
2. **F1 for good:** make v3 the default send format once older app builds are gone (then v1 is read-only).
3. **F4, recipient side:** short-lived prekeys published by the recipient (X3DH or a ratchet) — relay storage and an app change.

The Lean model (`lean/ViperCli/Protocol.lean`) states v1 and v3 at the level of who can open a message, and the seen-set
without its bounds; key schedules and byte formats are checked in Go only (`lean/PROOFMAP.md`).
