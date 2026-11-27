# viper-cli: protocol findings (2026-11-27)

Found while modelling the client in Lean (`lean/ViperCli/Protocol.lean`) and checked against `main.go`. The wire protocol is
**not changed** here: the iOS/macOS app and the relay must stay compatible. Each finding has an expected-vuln Go test
(`vuln_test.go`): it passes while the weakness exists and fails once it is fixed.

Threat model: the relay (or anyone on the path who can inject RLDP queries) is NOT trusted with content. E2E encryption is
supposed to hold against it.

Root cause of F1–F3: `encryptMessage` uses one static key per **unordered** pair, `SHA-256(X25519(mine, theirs))`, and
`aesgcm.Seal(nil, nonce, plaintext, nil)`. No associated data, so nothing but the plaintext is authenticated.

| # | Finding | Severity | Lean | Go test |
|---|---|---|---|---|
| F1 | **Reflection.** The relay takes my message to B, swaps `From`/`To` and delivers it back to me. It decrypts and is shown as a message *from B*, in my own words. | Medium: needs a malicious relay; it forges authorship by B of text I wrote, e.g. echoing a "yes" or a request. | `reflection` | `TestVulnReflection` |
| F2 | **Replay.** The same wire message can be delivered again at any later time. It opens again and is acknowledged again. The client keeps no seen-set of message ids or nonces. | Medium: needs a malicious relay; repeats commands or confirmations. | `replay_opens` | `TestVulnReplay` |
| F3 | **Time and id not authenticated.** `Timestamp` and `MessageID` sit outside the AEAD. The relay can set any time, and `/history` prints it. | Low–Medium: misleading order and time in history. Combined with F2, an old message looks new. | `ts_not_authenticated` | `TestVulnTimestampNotAuthenticated` |

Outside the model (see the Lean header), still worth the founder's attention:
- **Nonce reuse risk.** All traffic of a pair, in both directions, forever, uses one AES-GCM key with random 96-bit nonces. Rotation is due well before ~2^32 messages per pair, and one repeated nonce leaks the GCM auth key.
- **No forward secrecy.** A leaked `client_private.key` decrypts every past message of that identity that the relay stored. `/history` shows that the relay does store them.
- `/history` and the relay are trusted to return the right list. A relay can drop or reorder entries (Lean `history_is_relay_list`).
- A corrupt `client_private.key` silently becomes a new identity (`TestKeysCorruptFileIsReplaced`).
- `GetMessageHistory` prints `From[:8]`, so a relay-supplied `From` shorter than 8 characters panics the client. Not fixed, not tested.

## Proposed fix (needs the app and relay too: founder decision)

1. **New versioned content prefix** `ENC2|nonce|ciphertext`. Old clients keep sending and reading `ENC|`, new clients read both. The relay treats content as opaque and needs no change for this step.
2. **Direction and context in AAD:** `aad = "viper-msg-v2" || from_pub || to_pub || timestamp || message_id`, fixed-width binary. Pass it to `Seal`/`Open`. This fixes F1 (swapped header → tag fails) and F3 (rewritten time or id → tag fails).
3. **Per-direction keys** (defence in depth, same step): `k_dir = HKDF-SHA256(shared, info = "viper-v2" || from_pub || to_pub)`, so A→B and B→A never share a key. This also halves nonce-collision exposure per key.
4. **Replay:** a persistent seen-set of `(from, message_id)` per peer, bounded by a time window (for example, reject `timestamp` older than N days for live delivery, and dedupe ids inside the window). `/history` may show duplicates, labelled.
5. Later (bigger): ephemeral X25519 per session or a ratchet for forward secrecy.

After the fix: flip each `TestVuln*` into a regression test that asserts the attack is rejected. Change the Lean `Sealed` to carry `(src, dst, ts, id)` in the tag, and the theorems `reflection`/`replay_opens`/`ts_not_authenticated` become their negations.
