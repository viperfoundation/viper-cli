# Viper Bluetooth LE: spec as the app speaks it, and what viper-cli implements

Sources (all under `~/Desktop/viper/viper-apple/Viper/`): `BluetoothDiscovery.swift` (D), `BluetoothSession.swift` (S),
`BluetoothTransfer.swift` (T), `BluetoothLinkConsent.swift` (C), `BluetoothLinkRequestView.swift` (R),
`NearbyUsersView.swift` (N), `ContentView.swift` (CV), `Info.plist`. Longer doc in the private repo:
`viper-private/docs/bluetooth-discovery.md`. There is no Go BLE code in viper-private (the grep hits there are "nearby"
in the P2P rendezvous, `macos/mobile/p2p_rendezvous.go`, which only rides the BLE link as text, CV:7682-7712).

## 1. Summary

* Not the relay's `ENC|` record. A BLE link has its own session: Ed25519-signed ephemeral X25519 handshake, HKDF-SHA256,
  ChaCha20-Poly1305 records with a counter nonce (S:5-26). The chat text inside is plaintext JSON.
* Every app is both GATT peripheral and central (D:20-24). The CLI is central/initiator only (section 8).
* Identity is the app's chat identity: the raw 32-byte Ed25519 public key, shown as lower-case hex (D:176-177), i.e. the same
  key viper-cli already holds.

## 2. GATT table and advertising

| What | UUID | Properties | Cite |
|---|---|---|---|
| Service (advertised, FROZEN) | `8E7A1D01-5B1C-4E0B-9C62-56A5A0E3F001` | | D:113 |
| identity | `8E7A1D00-...-3F002` | read, 32 B raw Ed25519 key | D:114, D:2088 |
| challenge | `...3F003` | write, 32 B nonce | D:115, D:2089 |
| proof | `...3F004` | read, `0x01 \|\| 64 B sig` | D:116, D:2090 |
| session | `...3F005` | read+write: HELLO written, REPLY read | D:117, D:2091 |
| inbox | `...3F006` | write (with response), central to peripheral | D:118, D:2092 |
| outbox | `...3F007` | notify, peripheral to central | D:119, D:2093 |
| side-car service (never advertised) | `8E7A1D02-...-3F001` | | D:130 |
| fastInbox | `8E7A1D00-...-3F008` | write + write-without-response | D:131, D:2099-2102 |

Advertisement: service UUID only, no name, no key (D:17-19, D:2067-2078). Advertising is opt-in "Visible to people nearby",
default ON, never in Anon Mode (N:113-118). The service UUID is the schema version: do not change the table (D:98-112).
The side-car is optional: a central that finds it writes without response (several packets per connection event), else uses
`inbox` (D:1575-1583).

## 3. Discovery handshake (central side, what a scanning phone does to every advertiser)

1. Scan filtered by the service UUID, allow duplicates, restart every 10 s (D:1282-1294, D:283). A peer unseen for 25 s
   drops off (D:271); a verified address is re-challenged only after 60 s (D:274).
2. Connect, discover service `...F001` (+ `...F002`), its characteristics (D:2255-2290).
3. Read `identity` (32 B; skip if it is our own key), write a fresh 32 B random nonce to `challenge` (with response), read
   `proof` (D:2309-2322, D:2318, D:2330-2358).
4. Verify `proof = 0x01 || Ed25519sig` over the ASCII `viper-ble-proof-v1|<nonce hex>|<prover key hex>` against the identity
   key (D:143-170). The peripheral never signs central-supplied bytes verbatim (domain tag, D:34-40).
5. 20 s timeout for the whole handshake (D:279). Found is not linked: a link follows only if consent exists (section 6).

Proves "someone in range holds that key now"; not distance (D:64-70).

## 4. Session handshake (initiator = central, on the same connection)

Initiator subscribes to `outbox` first (D:1595, D:2368-2376), then:

```
HELLO = 0x01 || id_i(32) || eph_i(32) || sig_i(64)    written to `session` WITH response
  sig_i = Ed25519(sk_i, "viper-ble-session-v1|hello|<id_i hex>|<eph_i hex>|<id_r hex>")
REPLY = 0x01 || eph_r(32) || sig_r(64)                read from `session`
  sig_r = Ed25519(sk_r, "viper-ble-session-v1|reply|<id_r hex>|<eph_r hex>|<id_i hex>|<eph_i hex>")
shared = X25519(eph_own, eph_peer)
k_i2r || k_r2i = HKDF-SHA256(shared, salt = "viper-ble-session-v1", info = id_i||eph_i||id_r||eph_r, 64 bytes)
```
(S:5-26, S:48-82, S:86-110, D:1963-1990). id_r is the key proven in discovery. The responder establishes when the REPLY was
read AND the central subscribed (D:2061-2063). 20 s session timeout (D:1585-1592).

## 5. Records, framing, MTU

* Record: one ChaCha20-Poly1305 key per direction; nonce = `00 00 00 00 || counter(u64 BE)`; counter starts at 0 and only
  grows; the receiver rejects `counter <= last` (S:28-33, S:112-141).
* Wire frame = `u16 BE length || u64 BE counter || ciphertext || 16 B tag`, length counts everything after itself (S:28-33,
  S:116-125). Max plaintext 16 KiB (S:56-57).
* Chunking: every frame is cut into pieces of the link's write size and each frame starts on a piece boundary (D:1609-1633).
  Central write size = `maximumWriteValueLength(.withoutResponse)` (MTU-3), minimum 20 (D:1635-1649). Peripheral side uses
  `maximumUpdateValueLength`.
* Reassembly (`BLEFrameAssembler`, S:183-246): frame start needs length in [24, 16384+64] and, once one frame authenticated, a
  counter in (last, last+1,000,000]; otherwise the buffer is dropped and the next piece is tried. A lost piece costs its frame
  and at most one neighbour. A frame that fails to authenticate is skipped; 12 in 30 s drop the link (D:1746-1754).

## 6. Consent (C)

* A link opens only toward someone we asked for (Connect) or allowed (C:12-17). Request window 60 s, retry 3 s, decline quiet
  period 10 min, our Connect counts as consent to their dial for 10 min (C:30-35, D:1302-1306).
* A HELLO from an unasked key is refused with ATT `writeNotPermitted` and turns into a card on the phone: "<name> wants to
  connect over Bluetooth ... Allow only people you know." with Decline / Allow (D:2009-2022, R:75, R:94-114). After Allow the
  phone treats us as requested and answers our next HELLO (C:78-81, C:124-138), so the CLI keeps retrying HELLO every 3 s
  during its 60 s window. Saved contacts are asked too (C:133-136).
* A link that came up once is `paired`: redialled and answered until Disconnect/Decline/refusal (C:140-144, C:104-109).
* Simultaneous initiation: the link initiated by the smaller key survives (D:2024-2031). Irrelevant for a central-only CLI.

## 7. Payloads, acks, retries, pipeline

* Chat payload = JSON `{"t":"msg","id":"<64 hex>","ts":<unix ms>,"text":"..."}`; ack = `{"t":"ack","id":"<id>"}` (S:58-63,
  S:249-265). Swift's JSONEncoder does not sort keys: parse as a map. `id` is 32 random bytes in hex (CV:9400-9407), the same
  shape as the relay MessageID the CLI already makes (`newChatMessageID`).
* Receiver acks only after the host took the message (D:1720-1731). Unacked messages are re-sent every 6 s, 4 tries, 120 s,
  and again when a link comes up; the receiver merges by id (D:376-378, D:1856-1873, D:1876-1900).
* Other frames (first byte < 0x20, T:28-60): CAPS `0x01 ver feat`, bulk OFFER/STATE/CHUNK/DONE/CANCEL, WIFI_*, RANGE,
  NEAR_TOKEN, GEO. A peer that never answers CAPS is "chat only" (D:~25-30, T:28-36). The CLI sends no CAPS and ignores all of
  them. Chat JSON starts with `{` (0x7B), so the two never mix (T:28-31).
* App pipeline: `onMessage` becomes `handleIncomingMessage("FROM:..|CONTENT:<text>|MESSAGEID:<id>|TRANSPORT:BLE")`; `onAck`
  moves the bubble pending to sent (CV:7592-7599). Sending is route-planned: a linked peer takes the Bluetooth route first,
  else relay (CV:10990-11005, RoutePlanner). Control text (edits, reactions, `VIPER-P2P-OFFER:`) rides as ordinary `text`
  (CV:7682-7712, 10975-10982).
* No `ENC|` anywhere on this path: the text is what the relay path calls "decrypted". In viper-cli it joins the same code after
  decryption: seen-set (sender, id), `openPlain` (vcap markers stripped, announce pins), `showChat`, chats store.

## 8. What the app shows

People Nearby sheet: list of verified peers with a Connect button (-> "Asked" while the request is open), "Linked" badge,
Disconnect, distance, radar (N:589-690, 773-800, 866). Request cards with Allow/Decline (R). Local notification "Wants to
connect over Bluetooth" when backgrounded (CV:7608-7615). Expired request: "Bluetooth: <name> didn't connect. Tap Connect to
try again." (CV:7617-7619). Bluetooth messages carry `TRANSPORT:BLE`.

## 9. Out of scope here

`NearbyWiFiLane.swift` (AWDL files, Apple-only), `NearbyRanging.swift` / `NearbyDistance.swift` (UWB, RSSI radar, GEO),
bulk file transfer (T). A CLI user is told nothing about them; files are not sent over Bluetooth.

## 10. Role decision: central only

Interop needs only ONE side to dial. The phone is a peripheral by default (visible = ON), so the CLI as central finds it,
proves it, and sends HELLO; the phone's user taps Allow. The reverse (a phone user finds the CLI in People Nearby and taps
Connect) needs the CLI to advertise and run a GATT server: tinygo/bluetooth has no GATT server on macOS (section 11), so the
CLI would not show up in the phone's list. Documented limit; the Radio interface (ble_engine.go) leaves room for a
peripheral role (CoreBluetooth `CBPeripheralManager` via `github.com/tinygo-org/cbgo`, which has it; BlueZ and WinRT servers
exist in tinygo/bluetooth `gatts_linux.go` / `gatts_windows.go`).

## 11. Library: tinygo.org/x/bluetooth v0.17.0 (BSD-3-Clause, `LICENSE`; cbgo is Apache-2.0)

| | macOS (CoreBluetooth, cgo) | Linux (BlueZ over D-Bus) | Windows (WinRT) |
|---|---|---|---|
| central: scan, connect, read, write, write-without-response, notify | yes (`gap_darwin.go`, `gattc_darwin.go`) | yes (`gattc_linux.go`) | yes (`gattc_windows.go`) |
| scan with a service filter | NO: `a.cm.Scan(nil, ...)` (`gap_darwin.go:60`), so we scan with cbgo ourselves (`ble_scan_darwin.go`) | filter in callback | filter in callback |
| peripheral: advertise + GATT server | NO (`gatts_other.go` is an empty stub) | yes (`gatts_linux.go`) | yes (`gatts_windows.go`) |

Why the macOS filter matters: an iPhone whose app is in the background puts its service UUID in the advertisement's overflow
area; macOS reports that only to a scan that names the service. Only Linux/Windows peripheral and Linux/Windows/macOS central
were designed for; only macOS central was run (section 12). Untested: Linux and Windows radios (compile-checked for
darwin only; cross-builds need cgo for darwin and are not attempted).

Build: `go build -tags ble` (cgo on macOS). Default build has `ble_radio_stub.go` and no cgo: `-ble` prints "this build has
no Bluetooth". `go.mod` gains tinygo bluetooth + cbgo + (Linux/Windows) dbus, go-ole, winrt-go as indirect requirements; they
compile only under the tag.

## 12. macOS permission for a bare CLI binary

Observed on this Mac (macOS 26 / Darwin 25.5): a plain `go build -tags ble` binary run from a terminal scanned and connected
with NO prompt and no Info.plist: TCC attributes Bluetooth to the "responsible process", the terminal app that launched it,
which already had the permission. Expectations, not tested here: a terminal without the permission gets the system prompt once
(naming the terminal app); a binary started by launchd/ssh/cron has no responsible app and CoreBluetooth reports
`unauthorized` (tinygo returns "bluetooth is not authorized for this app"); the fix then is to embed an Info.plist with
`NSBluetoothAlwaysUsageDescription` (`-ldflags "-extldflags -Wl,-sectcreate,__TEXT,__info_plist,Info.plist"`) and ad-hoc/
Developer-ID sign it. The release binaries are already Developer ID signed + notarized, so only the plist is missing.

## 13. Live check (this Mac, 2026-12-04), discovery only, no HELLO sent

* Plain tinygo scan (no filter): a Viper advertiser at -47 dBm was reported while its app was in the foreground; minutes later
  the same scan saw the same CoreBluetooth id WITHOUT the service UUID (overflow area), confirming the filter issue above.
* `VIPER_BLE_LIVE=1 go test -tags ble -run TestBLELive -v` (25 s): filtered scan, connect, identity read, challenge write,
  proof read and Ed25519 verification all succeeded against a real Viper device
  (key `c1f224f3dbedf2f4d4f9d1c6e17ad90181401c67b9315427b71de442eff3d7c2`, -65 dBm). No message was sent and no link was
  requested (a HELLO would pop an Allow card on that person's device).

## 14. Not verified

Session handshake and chat against a real phone (needs someone to tap Allow); Linux and Windows radios; CLI as peripheral;
how a phone in the background answers a CLI connect (iOS may need the app awake). Golden bytes for HELLO/REPLY/records/proof
come from compiling the app's own `BluetoothSession.swift` with CryptoKit (see `ble_proto_test.go`), so wire compatibility of
the crypto is checked, the GATT behaviour of a real phone is not. No app change is needed for the CLI-as-central design.
Minimal app change if the CLI should also be dialled by phones: none for the protocol (phone already dials any verified
advertiser it wants a link with); the CLI just has to run the peripheral role.
