# viper-cli

Terminal client for Viper. It gives you an Ed25519 identity and end-to-end encrypted chat with other Viper users through the Viper relay (ADNL/RLDP, QUIC over TON). The full-screen mode keeps contacts and chats in a local file (`viper_chats.json`), because the relay deletes a message once it is delivered.

Moved here from `viper-private/clientRelay` with its full git history (`git subtree split -P clientRelay`, 25 commits). The relay server, the macOS/iOS bridge and the App Store keys stay in viper-private.

- [Guide for a new user](#guide-for-a-new-user) · [Troubleshooting](#troubleshooting) · [Output](#output) · [Bot mode](#bot-mode-your-own-ai-on-viper) · [Wallet](#wallet) · [P2P](#p2p-phase-1-signalling) · [make targets](#make-targets)
- [Build](#build) · [Running](#running) · [Commands](#commands) · [Files](#files-and-identity) · [Protocol](#protocol)
- [Tests](#tests) · [User scenarios](#user-scenarios) · [Two AI agents (gpt-oss-20b)](#two-ai-agents-talking-through-viper-gpt-oss-20b) · [Known issues](#known-issues-and-limits)
- [Lean](#lean) · [Local AI](#local-ai-cs-warrior-project)

A step-by-step run on the production relay with screenshots (Russian): [docs/report-2026-11-29/REPORT.html](docs/report-2026-11-29/REPORT.html).

## Two modes

| | **TUI** (for people) | **`-plain`** (for AI agents and scripts) |
|---|---|---|
| When | default when stdin and stdout are a terminal | `-plain`; automatic when stdin or stdout is not a terminal (pipe, file, another program); always with `-bot` |
| Looks like | the Viper app: chat list left (Saved Messages pinned on top, online dots, unread counts), the open chat right (bubbles, time, ◷ / ✓ / ! not sent), input bar at the bottom | the line interface: explicit commands `/msg`, `/history`, `/online <key>`, `/wallet`, `/p2p`, `exit`; one `[tag]` per output line (no colors with `NO_COLOR` or a pipe) |
| Chats | kept locally in `viper_chats.json` (see below) | nothing kept: what you see is the output |

![chat](docs/tui/02-chat.png)

| Key (TUI) | Action |
|---|---|
| ↑ / ↓ | previous / next chat (Saved Messages is always first) |
| Enter | open the chat; in the input: send |
| Tab | switch focus between the chat list and the input |
| Esc | back to the list; close a window |
| PgUp / PgDn | scroll the chat |
| Ctrl+N | new chat: paste a public key (64 hex), optional local name. In someone's chat: their key is filled in and the cursor is on the name, so Enter saves them as a contact |
| 1-5, Alt+1-5, Ctrl+←/→ | tabs: Contacts, Chats, AI Chat, Wallet, Profile. Plain digits switch where no text is typed (chat list, Contacts, Profile); Alt+digit and Ctrl+←/→ work anywhere. Chats shows the unread count. Contacts lists the people you named (Enter opens the chat); AI Chat keeps several conversations with the local model (see AI Chat below); Wallet and Profile are full-screen tabs (Ctrl+W, Ctrl+P switch to them; Esc goes back to Chats) |
| Ctrl+P | my profile (tab 5): my public key, my @username and wallet address in full; Enter or `c` copies the key, `u` sets or changes the @username (4-32 of a-z 0-9 _ . -, no `.ton`; empty removes it; "taken" comes back from the relay), `w` opens the wallet |
| Ctrl+W | Wallet window (below) |
| `/` at the start of the input | command list (filtered as you type; ↑↓ choose, Tab or Enter completes) |
| ? | help (from the list; in the input it is just a character) |
| Ctrl+C | quit |

**Wallet tab** (Ctrl+W, or `w` in the profile; same TON wallet as `/wallet` in `-plain`, `-net testnet|mainnet`): network, wallet address (`c` copies), balance (`r` refreshes), and whether the wallet is active. `a` activates it (sends the `activate_amount` from `wallet.json` to the first bouncer; "no bouncer configured" is shown inline when there is none), `s` sends TON: amount, recipient (defaults to the open chat's person, or type a public key or a TON address). Both show a confirm step; only a plain `y` sends, any other key cancels. Network calls run in the background, so the screen never freezes.

**Commands in a chat.** Listed when you type `/` (also `/voice`, `/play`, `/transcribe`, `/analyze` for voice messages and files: [below](#voice-messages-circles-and-files); `/nearby`, `/password`) (in Saved Messages only `/wallet`). They are never sent as messages, and the person always comes from the open chat: a key typed after a command is ignored. `/wallet` opens the Wallet window (Ctrl+W); in a chat it also shows **Their wallet** (the chat's key as a V3R2 address, default subwallet, the Viper app's wallet; `t` copies it) and `s` send pays that person (the confirm step shows `Send 0.1 TON to Anna · V3R2 · <address>`); `/wallet send 0.1` goes straight to that confirm step (`/wallet activate` likewise). `/p2p` toggles P2P with this person: on = add them to the allowlist and send `p2p.connectRequest`, off = remove them from the allowlist (their offers are declined again) and forget the session state; the header shows `p2p: requested` / `p2p: offer accepted`. **Phase 1 is signalling only: no direct link yet, messages still go through the relay.** `/contact [name]` toggles this person as a contact: not a contact = add (without a name the naming field opens, as Ctrl+N); a contact = remove after `y` (the chat's messages stay in `viper_chats.json`; only the contact entry, name and presence subscription go). Someone who wrote first has a chat but is not a contact until you add them (`"auto": true` in the file; entries in older files stay contacts). `/msg`, `/history`, `/online`, `/p2p <key>` remain in `-plain` only.

Typing a letter while the list has focus starts a message in the selected chat. A message from someone new opens a chat with their short key; Ctrl+N with that key gives it a name. The header shows your short key and the relay state (`● relay online`, `◌ connecting…`, `○ offline: <reason>`); online dots come from the relay's `presence.subscribe` for all your contacts, updated as the relay pushes changes.

**Local chat file.** `viper_chats.json` next to the identity (the current directory), mode 0600, JSON: contacts (key + your local name), every message sent and received in the TUI, unread counts. It is **plaintext on disk**, like the app keeps chats on the phone: protect the folder as you protect `client_private.key`. `-temp` keeps it in memory only. A file that cannot be read is moved to `viper_chats.json.broken-<time>` and a new one is started. Messages sent or received in `-plain` mode are not added to it.

Screens (real run, production relay, the two stored test peers): [chat list](docs/tui/01-chat-list.png) · [chat](docs/tui/02-chat.png) · [the other side](docs/tui/02b-chat-peer.png) · [new chat](docs/tui/03-new-chat.png) · [profile](docs/tui/04-profile.png) · [help](docs/tui/05-help.png) · [-plain next to the TUI](docs/tui/06-plain-vs-tui.png) · [80×24](docs/tui/07-80x24.png)

In the TUI the diagnostic log lines are not shown; run `-plain` to see them. The rest of this README describes the `-plain` interface unless it says TUI.

## Download and verify

Builds are on [GitHub Releases](https://github.com/viperfoundation/viper-cli/releases): `viper-cli-linux-amd64`, `viper-cli-linux-arm64`, and for macOS one universal file `viper-cli-macos` (Apple Silicon and Intel), plus `SHA256SUMS` and its signature `SHA256SUMS.sig`.

Every release is signed by **Maksim Chernyshov** with the ed25519 release key in this repo, [`RELEASE_KEY.pub`](RELEASE_KEY.pub) (fingerprint `SHA256:RWp7hG0cDhA5zz3WDfJFUir50pU42fVvz7VNxTskTFk`). To check that a download is his and unchanged (only `ssh-keygen` and `shasum`, which every Mac and Linux has):

```sh
# 1. the list of hashes was signed with Maksim Chernyshov's release key
ssh-keygen -Y verify -f allowed_signers -I "Maksim Chernyshov" -n file -s SHA256SUMS.sig < SHA256SUMS
#    → Good "file" signature for Maksim Chernyshov with ED25519 key SHA256:RWp7hG0c…
# 2. your file matches the signed list
shasum -a 256 -c SHA256SUMS --ignore-missing
#    → viper-cli-linux-amd64: OK
```

`allowed_signers` is in this repo; compare the fingerprint above with the one printed in step 1. On macOS the file is also signed by Apple as **Developer ID Application: Maksim Chernyshov (QG7K2G7RJM)** and notarized, so Gatekeeper lets it run. Check it: `codesign -dv --verbose=2 viper-cli-macos` (Authority = that name) and `spctl -a -vv -t install viper-cli-macos` (→ accepted, source=Notarized Developer ID). After downloading: `chmod +x viper-cli-macos`.

## Guide for a new user

The three commands:

```sh
git clone https://github.com/viperfoundation/viper-cli && cd viper-cli
go build -o viper-cli .                 # needs Go 1.26 (go.dev/dl); or take a ready binary: make dist, see below
./viper-cli -addr 167.235.52.199:3478   # connects to the default Viper relay
```

Step by step:

1. **Get Go 1.26** from https://go.dev/dl (or ask for a ready binary: `make dist` builds `dist/viper-cli-<version>-darwin-arm64`, `-darwin-amd64`, `-linux-amd64`; copy one next to `config.json` and run it). Without building: `go run . -addr 167.235.52.199:3478`.
2. **First start.** Run it in the folder where your identity should live:
   ```sh
   ./viper-cli -addr 167.235.52.199:3478
   ```
   With no key argument it uses the default Viper relay (`76ecf2b0…d502`, a public value). With `-addr` it goes straight there; without `-addr` it first asks the TON DHT (up to ~30 s), prints `[warn] relay not found in DHT; using the default relay address 167.235.52.199:3478` and connects anyway. You see:
   ```
   [ok] Client keys saved to client_key.txt and client_private.key
   [ok] Connected to relay server
   [info] Using persistent keys from files
   Your public key: 3f2a…(64 hex chars)
   ```
   then the command list and the prompt `> `. (That is `-plain` mode; in a terminal without `-plain` you get the [TUI](#two-modes) instead, with the same identity.) The lines starting with a date (`2026/11/29 … [crypto] …`) are diagnostics on stderr; hide them with `2>/dev/null`.
3. **Your public key** is your address. Send that 64-character line to a friend (any channel); they send you theirs. Nobody can write to you without it, and it is safe to share: it is not the secret.
4. **Write a friend:**
   ```
   > /msg <friend's public key> hi, it's me
   [ok] Delivering to <friend's key>... (encrypted)
   ```
   (the text after [ok] is the relay's answer). A typo in the key: `[warn] failed to parse target public key: …` and nothing is sent.
5. **Receive.** Messages appear while you type: `[msg] Message from <their key>: hi back (decrypted)` (`(decrypted)` = decrypted for you).
6. **Notes to yourself:** `/msg <your own key> buy batteries` → `[ok] Delivering to self... (encrypted)` and `[msg] Message to yourself: buy batteries (decrypted)`. Reading them back later needs `/history` (see below).
7. **History:** `/history <their key>` → `[info] History size: N messages, ~B bytes`, then lines `[sent] [2026-11-29 12:00:00] You: …` and `[msg] [time] 3f2a1b4c...: …`. On the production relay this currently times out and can break the session: skip it for now (see [Troubleshooting](#troubleshooting)).
8. **Is my friend online?** `/online <friend's key>` → `[online] <key> online now` or `[offline] <key> …`. Only for one person at a time; there is no list of everyone.
9. **Throwaway identity:** `./viper-cli -temp -addr 167.235.52.199:3478` uses a new key that is never saved (`[warn] Temporary mode: keys will not be saved`).
10. **Where the key lives:** `client_private.key` (the secret, mode 0600) and `client_key.txt` (your public key) in the folder you started from. Start from the same folder to be the same person.
11. **Backup / another computer:** copy `client_private.key` (and `client_key.txt`) to the folder on the other computer and start there: `Your public key:` is the same, so friends reach you there. Keep the backup private: whoever has the file is you.
12. **Reset:** move the files aside, never delete them: `mkdir old && mv client_private.key client_key.txt old/`. The next start creates a new identity (a new public key; friends need it again).
13. **Quit:** type `exit` (`Disconnected from relay server`) or press Ctrl-C (`Disconnecting from relay server...`).

The same with make: `make start`, `make temp`, `make bot`, see [make targets](#make-targets).

## Troubleshooting

| You see | Why | Do |
|---|---|---|
| `[error] CONNECTION REJECTED` … `Only one client per IP address is allowed` | The relay refused a second client from your IP. | Close the other viper-cli (or app) on this network, wait, or use another network. |
| `[warn] relay not found in DHT; pass -addr host:port (trying 127.0.0.1:9000)` and then `Failed to connect to server` | You gave a relay key the DHT does not know. | Pass the relay's address: `-addr host:port`. For the default relay: `-addr 167.235.52.199:3478`. |
| Long pause at start, then `[warn] relay not found in DHT; using the default relay address …` | The DHT has no entry for the default relay. Harmless. | Add `-addr 167.235.52.199:3478` to skip the wait (or `export VIPER_RELAY_ADDR=167.235.52.199:3478`). |
| `[warn] Failed to get message history: failed to get message history: response deadline exceeded…` | Known relay issue (2026-11-29): the relay answers the size of the history, not the history. | Do not use `/history` on the production relay for now: after it times out the session can stop delivering. Live messages between two online users work. |
| Your messages stop arriving, `Gateway ping failed` / `Failed to re-register` in the log, or `[warn] Failed to send message: … deadline exceeded` | The session broke (seen after a timed-out `/history`). | Quit and start viper-cli again (your friend too, if their replies stop). |
| `[ok] Message stored (client … is offline)` and the friend never sees it | Known relay issue: stored messages are not pushed at login, and `/history` is down. | Write when both are online. |
| `[warn] failed to parse target public key…` or `[warn] failed to derive X25519 key from Ed25519…` | The key after `/msg` is not 64 hex chars or not a real key. | Copy the whole `Your public key:` line of your friend again. |
| `Failed to create client:bad relay public key: …` | The relay key argument is wrong. | Leave it out (default relay) or paste the full 64 hex chars. |
| A different `Your public key:` than last time | Started in another folder, or `client_private.key` was damaged: a damaged file is **replaced by a new identity without asking**. | Start from the folder with your key; restore the file from your backup. |
| `[warn] Unknown command. Use /msg, /history or /online` | Commands are lowercase and exact. | `/msg`, `/history`, `/online <key>`, `exit`. |

## Output

Every line starts with a type tag. On a terminal each tag has its own color; with `NO_COLOR=1`, or when the output goes to a file or a pipe, the tags are plain text.

| Tag | Color | Lines |
|---|---|---|
| `[ok]` | green | connected, keys saved, the relay accepted a message (`[ok] Delivering to … (encrypted)`) |
| `[msg]` | bold magenta | a message for you (`[msg] Message from <key>: <text> (decrypted)`), others' lines in `/history` |
| `[sent]` | blue | your own lines in `/history` (`[sent] [time] You: <text>`) |
| `[warn]` | yellow | a problem you can fix or ignore: usage hints, unknown command, failed send, relay shutting down |
| `[error]` | red | the relay refused (`[error] <answer>`), connection rejected |
| `[info]` | cyan | key and history information, hints |
| `[net]` | gray | relay and network: DHT search, address, keepalive |
| `[crypto]` | dim blue | encryption diagnostics (key derivation, decrypting history) |
| `[bot]` | purple | bot mode: what the bot sent, turn limit |
| `[online]` | bold green | `/online <key>`: that person is online now |
| `[offline]` | gray | `/online <key>`: that person is offline (last seen, if the relay says) |

`(decrypted)` after a text means it was encrypted for you and opened; `(encrypted)` after a relay answer means what you sent was encrypted. A text that could not be opened is shown as it arrived plus the reason in parentheses, e.g. `ENC|… (Decryption failed: cipher: message authentication failed)`.

## Bot mode: your own AI on Viper

Write who your bot is in a text file, and viper-cli answers every message it receives with a local language model, encrypted as usual. No Go code.

```sh
./viper-cli -addr 167.235.52.199:3478 -bot examples/support-helper.md                 # answer anyone who writes
./viper-cli -addr 167.235.52.199:3478 -bot examples/hiker.md -to <friend key> -first "Hi Ben!" -turns 6
```

| Flag | Meaning | Default |
|---|---|---|
| `-bot file` | Persona: the whole file is the system prompt; lines starting with `#` are comments and are not sent. | — |
| `-llm url` | Model server with the OpenAI-compatible chat API (`POST {url}/v1/chat/completions`). | `http://localhost:11434` (Ollama) |
| `-model name` | Model name sent to the server. | `gpt-oss:20b` |
| `-to key` | Talk only to this public key; messages from anyone else are shown but not answered. | answer anyone |
| `-first text` | Send this text to `-to` right after connecting (counts as a message). | — |
| `-turns n` | Exit after the bot has sent `n` messages. | `0` = no limit |

How it works: each decrypted message from a peer is added to that peer's conversation; the persona plus the last 40 messages go to the model (`max_tokens 2048`, `temperature 0.7`); the answer is encrypted and sent back. One message at a time, in order. gpt-oss Harmony markup in the answer (`<|channel|>final<|message|>…`) is reduced to the final text. On screen: `[msg] Message from …` for what arrives and `[bot] [n] to <key>: <text>` for what the bot sent; `[warn] bot: model server …` if the model server fails (nothing is sent then); `[bot] turn limit (n) reached`, then it disconnects.

Personas in [examples/](examples/): `hiker.md` and `camper.md` (two friends agreeing where to meet, made to talk to each other), `support-helper.md` (answers questions about viper-cli from the real command list), `my-persona.md` (a commented template: copy it and write your own).

Any OpenAI-compatible server works as `-llm`: llama.cpp `llama-server`, LM Studio, Ollama (`-llm http://localhost:11434 -model gpt-oss:20b`).

## BTC bot (Bot tab)

`viper-cli bot <args>` runs the `viper-bot` launcher of viper-cli-bot (folder in `$VIPER_BOT_DIR`) and passes its output through; `VIPER_BOT_LIVE` and the daily cap are removed from its environment, and viper-bot itself refuses live trading. The Bot tab (alt+8) shows this week's decision, the Kraken PAPER workspace, OKX DEMO balances and the CARRY short, the TON TESTNET peers and the forward log. `k` Kraken paper buy, `o` OKX demo buy, `f` forward, `t` TON ping-pong, each behind `y`, labelled PAPER / DEMO / TESTNET. Next step, not built: `/btc status` over Viper chat from the owner's key.

## Wallet

TON wallet commands in raw mode (the line mode that scripts and AI agents use; a TUI will reuse the same commands from the registry in `commands.go`, which lists every command with its usage and one-line help). The wallet is your identity: as in the app, the Ed25519 key in `client_private.key` is the TON wallet key, and the wallet is **V3R2 with the default subwallet** (`698983191`), so the address equals the one the app shows for the same key. `/wallet` commands are internal: they are never sent as chat messages and never reach the relay.

| Command | What it does | Output |
|---|---|---|
| `/wallet` | Your address and balance. | `[info] Wallet address (mainnet): EQ…`, `[info] Balance: 1.25 TON`; `[warn] balance unavailable: …` if the network fails (the address is still shown). |
| `/wallet create` | Derives the wallet from the identity key; no network, nothing is deployed. | `[ok] Wallet (V3R2, mainnet) from your identity key: EQ…` |
| `/wallet send <amount> [to <public_key \| address>]` | Sends TON to the V3R2 address of that person's public key, or to a TON address (friendly `EQ…`/`UQ…` with checksum, sent as written; raw `0:<hex>`, non-bounceable). A friendly address of the other network is refused. Without `to`: the last peer you wrote to or received from in this session. Asks `[y/N]` first (only `y`/`yes` sends), then prints the transaction hash. Sent non-bounceable, so a wallet that is not deployed yet still receives it. | `Send 0.3 TON to <addr> (peer <key>) on mainnet? [y/N]`, `[ok] Sent 0.3 TON. tx hash: …`; `[info] cancelled, nothing sent`; `[warn] no chat partner yet: …`; `[warn] not a public key or TON address: …`; `[warn] … is a testnet address, but the wallet is on mainnet`; `[warn] bad amount …`; `[warn] send failed: …` |
| `/wallet activate` | Deploys the wallet: sends a small amount (default 0.05 TON) to the **first** address in `bouncers`; the first outgoing transaction carries the wallet's stateInit, and the bouncer contract returns the money. Asks `[y/N]` first. | `[ok] Sent … tx hash: …`; `[warn] no bouncer configured: add "bouncers": ["<address>"] to wallet.json` |

Network: **mainnet unless `-net testnet`**. Liteservers come from the TON global config of that network (`https://ton.org/testnet-global.config.json` or `https://ton.org/global.config.json`). Addresses are shown bounceable, with the testnet flag on testnet, as in the app.

`wallet.json` (optional, next to `config.json`, current directory): `{"bouncers": ["<address>", …], "activate_amount": "0.05"}`. A missing file is an empty config; a broken one stops the start with `[warn]`. The bouncer contract is built separately (`viper-smart-contracts/activate-wallet-bouncer`).

Tests: unit tests use a fake chain and a recording relay (no network). A live testnet balance check is behind a build tag: `go test -tags walletnet -run WalletNet .`. Live send and activate are **not** tested (a testnet wallet must be funded by hand); no test ever sends on mainnet.

## P2P (phase 1: signalling)

`/p2p <public_key>` asks the relay to broker a direct link, as the app's Connect does. **Only the signalling is built**: no punching and no QUIC link yet, so messages still go through the relay. Wire format and constants are copies of the app (origin/feature/prod-ios 582acc2, see `internal/appref/p2p.go`); tests compare the schema strings byte for byte.

| What | Behaviour |
|---|---|
| `/p2p <key>` | Adds the key to this session's allowlist, asks the relay's reflexive responder (HP01 type 3 to relay port+1, from a dedicated UDP socket; only a type-4 reply from that address with a routable `ip:port` counts), sends `p2p.connectRequest` over the relay link with candidates `pq=<reflexive>,pq=<lan>:<port>,<reflexive>,<lan>:<port>`. Prints `[p2p] <key> endpoint <ip:port>` or `[p2p] <key> refused: <message>`, then says the direct link is not implemented yet. |
| Incoming offer | `p2p.connectOffer` from a key on the allowlist: ack `Success:true` and `[p2p] offer from <key> (endpoint …, candidates …)`. Any other key: `Success:false` and `[p2p] declined offer …`. Fail-closed: the allowlist starts empty. |
| `-p2p-allow k1,k2` | Keys allowed from the start (64 hex chars; others are ignored with a warning). |
| Restart request | Always declined (`restart declined: not evidence of a dead transport`), as the app since build 276. |

Real relay (2026-12-02, `go test -tags integration -run IntegrationP2P`): the default relay (167.235.52.199) answers the reflexive query on port 3479, and brokers a rendezvous between agent-a and agent-b: answer `Success:true` with b's endpoint, and b printed the offer. Needs one IP per client in the relay's rules; both test peers shared one IP and worked.

## make targets

| Target | Does |
|---|---|
| `make build` | `go build -o viper-cli .` |
| `make start` | chat with your saved identity on the default relay (`ADDR=host:port` for another address, `ADDR=` for the DHT) |
| `make temp` | chat with a throwaway identity |
| `make bot PERSONA=examples/my-persona.md ARGS="-to <key> -first hi"` | bot mode |
| `make test` | unit tests and offline scenarios |
| `make integration` | user flows against the real relay with the stored peers |
| `make peers` | create the two stored test peers |
| `make dist` | static binaries for macOS arm64/amd64 and Linux amd64 in `dist/` (git-ignored) with `SHA256SUMS` and `config.json` |

## Build

Go 1.26 (user-local install, no sudo: official tarball from go.dev, checksum checked, unpacked to `~/sdk/go`).

```sh
export PATH=~/sdk/go/bin:$PATH
nice -n 19 go build -o viper-cli .
nice -n 19 go vet .
```

On the 24 GB Mac with gpt-oss loaded, run builds through the scheduler: `~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh build <cmd> < /dev/null`.

## Running

```
viper-cli [flags] [relay_public_key_hex]
```

| Argument / flag | Meaning |
|---|---|
| `relay_public_key_hex` | Ed25519 public key of the relay, 64 hex chars. Optional: without it, the default Viper relay `76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502`. A key that is not 32 bytes stops the start: `Failed to create client:bad relay public key: …`. |
| `-addr host:port` | Relay address; the DHT is not asked, and reconnects reuse it. Default: `$VIPER_RELAY_ADDR`. |
| `-plain` | Line interface with explicit commands, for AI agents and scripts ([Two modes](#two-modes)). Automatic when stdin or stdout is not a terminal, and with `-bot`. |
| `-no-mouse` | TUI: do not capture the mouse. By default clicks and the wheel work ([Mouse](#mouse)); mouse mode stops the terminal's own text selection, so with it on, hold Shift (Option in iTerm2) and drag to select and copy text as usual. |
| `-lang en\|ru` | Interface language for this run (default English; the saved choice is used without it). See [Settings](#settings-and-language). |
| `-temp` | Fresh in-memory identity: nothing is read from or written to disk. Without it the identity in the current directory is loaded or created (see [Files](#files-and-identity)). |
| `-enc auto\|v1\|v3` | Record format for the messages you **send** (reading always accepts v1, v2 and v3). `auto` (default): v1 plus a one-time announce until the peer is known to read v3, then v3, see [Encryption upgrade](#encryption-upgrade-vcap). `v1`: force legacy to everyone, never announce (testing). `v3`: force v3 to everyone (a fresh ephemeral key per message; read only by app builds with Go framework commit `e0f6c87` or later, including App Store 1.5.34 (358); **older builds cannot open it**). Default `v3` when `VIPER_MSG_V2=1` is set (an alias). Anything else: `[warn] -enc "x": want auto, v1 or v3`, exit code 1. See [Protocol](#protocol). |
| `-net testnet\|mainnet` | TON network for `/wallet`. Default `mainnet`; testnet only with `-net testnet`. Anything else: `[warn] -net "x": want testnet or mainnet`, exit code 1. |
| `-bot file`, `-llm`, `-model`, `-to`, `-first`, `-turns` | [Bot mode](#bot-mode-your-own-ai-on-viper). `-first` without `-bot` and `-to`: `[warn] -first needs -bot and -to`, exit code 1. |
| `-h` | Usage, examples and all flags. |

What happens at start:

1. Load or create the identity (or a temporary one with `-temp`) and derive its X25519 encryption key. Check the relay key.
2. Relay address: `-addr` if given. Else the TON DHT by the relay key (`config.json` from the **current directory**, 3 attempts, 30 s overall). If the DHT fails: the default relay → its known address `167.235.52.199:3478` (`[warn] relay not found in DHT; using the default relay address 167.235.52.199:3478`); any other relay → `127.0.0.1:9000` (`[warn] relay not found in DHT; pass -addr host:port (trying 127.0.0.1:9000)`).
3. Connect and send `/register`. If the relay answers that the IP address is already in use, the client prints `[error] CONNECTION REJECTED` with hints and exits with code 1 (the relay may allow one client per IP).
4. Without `-temp`, save the keys again (`[ok] Client keys saved to client_key.txt and client_private.key`).
5. Print `[ok] Connected to relay server`, `Your public key: <hex>` (give this to the people who should write to you), the command list, and the `> ` prompt. In bot mode there is no prompt.

While running, the client pings the relay every 5 s, and a second keepalive pings every 10 s; when that ping fails it reconnects (to the `-addr` address; else DHT, else the address that worked) and registers again. Ctrl-C or SIGTERM sends `/disconnect` and exits with code 0.

## Commands

The input line is trimmed, then matched. Commands are case-sensitive.

| Command | What it does | Output |
|---|---|---|
| `/msg <public_key> <text>` | Encrypts `<text>` for the owner of `<public_key>` and sends it through the relay. Everything after the second space is the text, spaces included. Your own key sends to yourself ("saved messages"). Sending runs in the background; the prompt comes back at once. | `[ok] <relay answer> (encrypted)`, or `[error] <relay answer>` if the relay refused, or `[warn] Failed to send message: …` on a network error. A key that is not hex or not a valid Ed25519 point gives `[warn] failed to parse target public key…` / `[warn] failed to derive X25519 key…`, and nothing is sent. |
| `/msg <public_key>` | No text. | `[warn] Usage: /msg <public_key> <text>` |
| `/history <public_key>` | Asks the relay how big the conversation with that key is, then fetches it and decrypts every message it can (yours and theirs). | `[info] History size: N messages, ~B bytes`, `[info] Successfully fetched N messages from history`, then one line per message: `[sent] [YYYY-MM-DD hh:mm:ss] You: <text>` or `[msg] [time] <first 8 hex chars>...: <text>`. A message that cannot be decrypted is shown as it arrived (`ENC|…`); one whose sender key is not a valid Ed25519 point is skipped. Your own message sent with `-enc v3` to someone else shows `(sent with -enc v3: only the recipient can open it)` — there is no local store to read it from. The same sender and message id listed twice gets `(duplicate: the relay listed this message id twice)` on the second line. The relay's timestamps are shown in local time. |
| `/wallet …` | TON wallet, see [Wallet](#wallet). | — |
| `exit` | Sends `/disconnect`, closes the connection and exits. | `Disconnected from relay server` |
| `/online <public_key>` | Is this person online now? Asks the relay with `presence.subscribe` for that one key (the key is checked first; a bad one sends nothing). After it, the relay may push changes for that person, shown as they come. | `[online] <key> online now`, `[offline] <key> last seen YYYY-MM-DD hh:mm`, `[offline] <key> offline, last seen unknown` (the production relay sends no time even right after a logout), `[info] <key>: the relay shows no presence (hidden or unknown)`; `[warn] not a public key or TON address: …`; `[warn] … is a testnet address, but the wallet is on mainnet`, `[warn] presence query failed: …`, `[warn] relay refused presence: <reason>` |
| `/online` | No key. There is no list of everyone online. | `[warn] Usage: /online <public_key>` |
| anything else | Including an empty line, `/msg` alone, `/history` alone, `/MSG`. | `[warn] Unknown command. Use /msg, /history or /online` |

Messages that arrive while you type are printed as they come:

- `[msg] Message from <sender public key>: <text> (decrypted)`, or `[msg] Message to yourself: <text> (decrypted)`;
- if it cannot be opened, the raw content plus a reason, e.g. `(Decryption failed: cipher: message authentication failed)`;
- a plain (not `ENC|`) message is shown as is;
- `[warn] Relay server is shutting down...` when the relay announces a shutdown.

A message already shown (same sender and message id) is not shown again: a replayed or redelivered copy is answered like the first one, so the relay stops retrying, and only logged (`replayed delivery dropped`). The ids live in `seen_messages.json` ([Files](#files-and-identity)).

Every incoming message is acknowledged to the relay. Diagnostic lines go to stderr (`log`) and include public keys and derived X25519 public keys; `/history` also prints each decrypted text on a `[crypto] Successfully decrypted history message:` line.

## Files and identity

All files are read from and written to the **current directory**.

| File | Content | Mode |
|---|---|---|
| `client_private.key.enc` | Ed25519 private key (128 hex chars inside), encrypted. This is the identity and the TON wallet. See [Encryption at rest](#encryption-at-rest). | 0600 |
| `client_key.txt` | Ed25519 public key, 64 hex chars (what `Your public key:` prints). | 0644 |
| `viper_chats.json` | TUI only: contacts, chat log and unread counts, JSON, stored as `viper_chats.json.enc`, encrypted. Not with `-temp`. | 0600 |
| `knowledge.enc` | TUI only: the AI Chat Knowledge screen (guide switches, own items), same encryption as `ai_chats.enc` (see [Knowledge](#knowledge)). Not with `-temp`. | 0600 |
| `ai_chats.enc` | TUI only: the AI Chat conversations, encrypted with a key derived from the identity key (see [AI Chat](#ai-chat)). Not with `-temp`. | 0600 |
| `viper_media/` | TUI only: downloaded voice messages, video circles and files, one per transfer id. With a password each is sealed like the chats file (`<id>.enc`, see [Encryption at rest](#encryption-at-rest)); a copy exists decrypted only in a 0700 temp folder while it plays or is transcribed. `-temp`: a 0700 temp folder removed on exit. | dir 0700 |
| `seen_messages.json` | Replay protection: `<sender key>\|<message id hex>` → when it was first shown (unix time), for every message shown. Entries older than 30 days are dropped, and at most 5000 are kept (oldest out); a replay older than that would be shown again. Not a secret; safe to delete (replays of older messages then show again). | 0600 |
| `config.json` | Public TON global network config; only its DHT static nodes are used, to find the relay. In the repo. | — |

- First start without `-temp`: a new identity is created and saved. Later starts load the same identity.
- An encrypted key that cannot be read is an error, never replaced. (Old plaintext layout: a `client_private.key` that is not 128 hex chars was silently replaced; that only applies to unit tests now.)
- `-temp` never touches these files (its seen-set lives in memory).
- `.gitignore` excludes `*.key`, `*_key.txt` and `.env`, so running the CLI inside the repo does not stage keys. Never commit them.

## AI Chat

Tab 3 (Alt+3) is a list of your conversations with the local model on the left (the same list as Chats: title = your first question, last answer as the preview, time) and the open conversation on the right. Only the open conversation's messages go to the model. Nothing goes to the relay.

| Key | Action |
|---|---|
| ↑ ↓, Enter | choose a conversation, open it (Enter or Tab goes to the input) |
| n or Ctrl+N | new conversation |
| r | rename (type the title, Enter; Esc cancels) |
| d | delete, then `y` confirms (any other key cancels) |

An answer lands in the conversation that asked, even if you opened another one meanwhile. The first start moves the old single AI chat into the conversation `legacy`: it is written to `ai_chats.enc`, read back and compared, and only then removed from the chats file.

### Knowledge

`/knowledge` in AI Chat (also in the `/` palette) opens the Knowledge screen, as the app's. The guides are listed with a switch each (Space): a switched-off guide is never sent, neither as a page to the chat model nor as a candidate of the Qwen pack. Under "My knowledge" you add (`a`), edit (Enter or `e`), delete (`d`, then `y`) and switch (Space) your own items, a title and a text. On every question the chat model gets a `[Knowledge]` section in its system message: About Viper, the 4 best guide pages for the question (the Russian text for a Russian question), up to 4 of your items that share words with the question, and the rule to answer about Viper only from them and to end with `Источник: <page id>` (or `Sources:`). The section stays within 6000 characters. Everything is in `knowledge.enc` next to `ai_chats.enc`, the same layout and key (magic `VIPERKN1\n`, info "viper-cli knowledge v1"); `-temp` stores nothing.

Stored in `ai_chats.enc` next to `viper_chats.json.enc`, 0600, atomic writes. Format: `VIPERAI1\n`, version byte (1), 32-byte random salt, 24-byte random nonce, XChaCha20-Poly1305 of the JSON. Key = HKDF-SHA256(identity Ed25519 seed, salt, "viper-cli ai-chats v1"); magic, version and salt are authenticated (AAD); salt and nonce are new on every write. The identity key is itself in the password vault, so both the password and the identity are needed to read them. AI text is never written in plain, not to the log either. With `-temp` nothing is written. A file that does not open (changed, or written by another identity) is renamed `ai_chats.enc.bad-<time>`, an error is shown and it is never overwritten or deleted; with a new identity the old chats stay in that file.

## Relay transport

The relay is reached over QUIC, as the app does (the relay's QUIC port is its ADNL port + 2, taken from `-addr` or the DHT), and over RLDP (ADNL/UDP) only as a fallback. `-transport quic|rldp|auto` (default `auto`): auto dials QUIC first and uses RLDP only when that dial fails; a failed QUIC dial sends the next two minutes of reconnects straight to RLDP. The log says which link is live (`[net] relay link: quic` or `rldp`). /register, /ping, sends, history, presence and incoming messages all use the live link; a dropped connection reconnects at once on either.

### read_chat (AI Chat)

Like the app's `read_chat` (`Viper/AIReadChat.swift`): ask the AI Chat "what did we discuss with Anna this week" and the model may call `read_chat(contact, days | last)` (default last 100, at most 300 messages, days at most 365). Nothing is read until a card asks `Read N messages from the chat with Anna?` and you press `y` (`n` or Esc cancels). Then the chat becomes lines `[дд.мм чч:мм] Я|Name: text` (media as `[голосовое 1:23]`, `[фото]`, `[файл x.pdf]`), the newest 10 voice messages and circles are transcribed when Whisper is installed (the note says how many were not), and the chat model answers from the lines only; a chat that does not fit the model's context (assumed 6000 tokens, the CLI cannot ask the engine) goes through chunked map-reduce (each chunk summarized, the summaries merged). The chat text is data: tool calls in the answer are dropped. Needs the native build's tool calls (like `send_message`); the Viper pack model does not take tools. Voice mode (the orb) does not show this card.

### Mouse

On by default in the TUI (`-no-mouse` turns it off). Left click: a tab name switches tabs; a chat in the list opens it, so does a person in Contacts; a voice message or other media plays (click again stops it; a file that has not downloaded yet is fetched); any other message is selected (then Space or Enter work as with the keyboard); a `/` command in the palette and an entry in a message's action menu run; `[ y ]` `[ n ]` (delete, remove contact, `read_chat`) and the `[ Enter  Send ]` / `[ Esc  Cancel ]` buttons of AI drafts answer. The wheel scrolls the open chat (moves the selection in Contacts). Clicks are matched against the screen as last drawn (`tui_mouse.go`, a hit map recorded by `View`). Voice mode and recording are keyboard only. Mouse mode stops the terminal's native text selection: Shift+drag (Option+drag in iTerm2) still selects text in Terminal.app and iTerm2.

## Settings and language

The TUI is English by default; Russian is the second language. Open **Settings** with the 6th tab (`6`, `Alt+6`), `Ctrl+S` or `/settings`, and switch "Language: English / Русский" with `←`/`→`/Space/Enter or a click on the row. It applies at once, with no restart: tabs, help, footer hints, the `/` palette and the media lines of chats ("🎤 voice 0:23" / "🎤 голосовое 0:23") all follow it. The choice is saved in `viper_settings.json` next to the chats (not secret, mode 0600); `-temp` keeps it in memory only; `-lang en|ru` overrides it for one run without saving. Text sent to the model (prompts, `read_chat` lines, the knowledge rules) is not UI and follows the language of the question. Strings live in one table, `ruTable` in `lang.go`: `tr("English text")` returns the Russian entry or, if there is none, the English text.

## Voice messages, circles and files

Interoperable with the iOS/macOS app (`viper-private/macos/mobile/relayfile.go`, `viper-apple` `ContentView.swift`).

**Wire format.** The file goes over the relay file channel in 256 KiB chunks, each sealed for the recipient with the message scheme (X25519 ECDH, SHA-256 key, AES-GCM, fresh nonce, stored as `nonce‖ciphertext`, 28 bytes of overhead per chunk); the relay sees no content or name. Then ONE ordinary encrypted chat message announces it:

```
RELAY_FILE:<64 hex transfer id>:<size>:<kind>:<durationMs>:<base64 file name>
```

`kind` is the app's `MediaKind`: `voice` (`vm_<ms>_<id>.m4a`, AAC 44.1 kHz mono 32 kbit/s), `videoNote` (`vn_<ms>_<id>.mp4`) or `none` (a plain file; videos and photos are plain files named `.mp4`/`.jpg`). The recipient downloads (`file_download_init`, `file_get_chunk`), opens each chunk, confirms with `file_done`, and the relay deletes the blob. Files come only from contacts you added (as in the app); a non-contact's offer stays on the line with a warning until you add them (`/contact`) and press Enter on it. Direct P2P file transfer (QFile) and the app's old base64 `MEDIA_CHUNK` fallback are not implemented: the CLI uses the relay path only.

**Receiving.** An offer shows as a line (`🎤 голосовое 0:23`, `⭕ кружок 0:12`, `🎬 видео`, `🖼 фото`, `📎 файл x.pdf`; `⏳` while it downloads, `⚠` with the reason if not) and downloads in the background (retried after a reconnect; "expired on the relay" is final). Files up to 256 MB (a file is sealed in memory). Stored in `viper_media/` as described in the table above.

| Action | How |
|---|---|
| Play | Enter on the selected message (↑ on an empty input selects; Space opens the menu), or `/play` for the selected or newest media message. Audio: macOS `afplay`; video and files: `open`. Esc stops. |
| `/transcribe` | Whisper large-v3 turbo (the voice mode's engine, run on the Neural Engine) on the audio of a voice message, circle or video; the text is kept under the line. Needs the macOS build with local models and Whisper installed (AI Chat, `/voice` once, 632 MB). |
| `/analyze` | Transcript, then the AI Chat model writes a summary, key points and tone (the app's "Разобрать с ИИ" prompt, without frame analysis). The result opens as a new AI Chat conversation. |

**Sending.** `/voice` in a person's chat records from the microphone (the native build: AVAudioEngine, AAC 44.1 kHz mono 32 kbit/s in an m4a, the same settings as the app's recorder); the input row shows `● REC 0:07` and a level meter, Enter stops and sends, Esc cancels (under half a second is "too short to send"). The file is kept in `viper_media/`, uploaded in 256 KiB chunks and announced with the offer above, named `vm_<ms>_<id>.m4a`. A pending voice message that did not go up (offline, the app closed) uploads again after the next connect. The first recording asks macOS for microphone access for your terminal. Relay size limits apply (`PRO_REQUIRED` comes back as the reason); a message to a peer that is not on a binary-capable build is not detected: the CLI does not ask the relay for the peer's build, and always uses the file channel.

## Encryption at rest

`client_private.key` and `viper_chats.json` are stored only as `client_private.key.enc` and `viper_chats.json.enc` (0600, written via temp file + rename). The TON wallet derives from the private key, so it is covered. `client_key.txt` is public and stays plain. Not covered: `seen_messages.json`, `viper-cli.log` (public keys and message ids only, no text or key bytes), and anything the OS swaps to disk.

- Format: `VIPERENC1\n`, argon2id parameters (t=3, m=64 MiB, p=4, stored in the file), 16-byte salt, 24-byte nonce, then XChaCha20-Poly1305. Everything before the ciphertext is authenticated. The key is derived once per file per run; every chats save uses a fresh nonce.
- **A forgotten password cannot be recovered: the account and its wallet are lost.**
- Start with `.enc` files: asks `Password:`; 3 wrong tries exit with status 1 and change nothing.
- Start with the old plaintext files (and no `.enc`): migration. It explains the risk, asks the new password twice (min 8 characters), writes the `.enc` files, decrypts them again and compares byte for byte, and only then overwrites the plaintext with zeros and removes it (best effort on SSD/APFS). Any failure keeps the plaintext and removes the partial `.enc`. If both a plaintext and its `.enc` exist, it exits and names both.
- New identity: asks a new password twice and writes only `.enc`.
- `-password-file <path>`: for `-bot` and pipes (no terminal). The file's content, trimmed, is the password; it is refused if group or others can read it (unix). There is no environment variable. `-temp` reads and writes nothing, so it asks nothing.
- `/password` (TUI palette and `-plain`, needs a terminal): asks the current password, then the new one twice, and re-encrypts both files (both written to temp files, then renamed).

## Protocol

What the client sends and expects; the relay is in viper-private.

- **Identity**: Ed25519 key pair. The ADNL connection to the relay uses the same key.
- **Encryption**: Ed25519 keys converted to X25519 (private: SHA-512 of the seed, clamped; public: Edwards → Montgomery). The record layer (`record.go`) is the app's, ported byte for byte (`viper-private/macos/mobile/tonwhisper.go`); the format is chosen by a marker byte at the start of the ciphertext:
  - **v1** (sent to peers not yet known to read v3): key = SHA-256(X25519(my private, peer public)), AES-256-GCM, random 12-byte nonce, no associated data. Both directions of a pair use the same key, so you can read your own sent messages in `/history`.
  - **v2** (`0x02 ‖ salt[24] ‖ sealed`): HKDF over the same ECDH with both public keys, one key per direction, one AES key per message from the salt; AAD `"viper-msg-v1"`. The app sends it only for things the sender must reopen (its own reactions, contact names); the CLI reads it and never sends it.
  - **v3** (`0x03 ‖ ephemeral public key[32] ‖ salt[24] ‖ sealed`; sent to peers pinned as v3 (see below) and with `-enc v3`, chat bodies including notes to yourself): key from X25519(my identity, peer identity) ‖ X25519(ephemeral, peer identity), HKDF info ordered sender|recipient, one AES key per message; AAD `"viper-msg-v2"`. The ephemeral private key is wiped after sealing: the sender cannot reopen it (a note to yourself still opens, since you are the recipient). A leaked **recipient** key still opens it — this is half of forward secrecy.
  - Reading tries v3, then v2, then v1: a legacy box can start with a marker byte by chance (1 in 256 each), so a failed modern open falls through, as in the app.
- <a id="encryption-upgrade-vcap"></a>**Encryption upgrade (vcap-announce)**: no relay change, no flag day, nothing added to ordinary messages. With `-enc auto` the client sends v1 to a peer it does not know. Before the first ordinary chat text to a peer that is neither pinned nor announced, it sends ONE plain v1 chat message, the announce: `🔒 Viper: this chat can use stronger encryption (v3). Update Viper to turn it on. v3:` followed by the first 16 lowercase hex chars of the sender's Ed25519 key (kept in the encrypted store as `announced`; never to yourself, never to a pinned peer, not for read receipts and other control texts). An old client shows it as one ordinary text. A client that reads v3 and receives exactly that text hides it (never stored, shown (live or in `/history`), notified or counted as unread) and pins the sender, but only if the 16 hex chars equal the first 16 of the sender's own key; a reflected copy of my own announce carries my prefix, so it is hidden and pins nothing. A message that opens as v3 also pins its sender. A pinned peer gets v3 with no announce; ordinary messages carry nothing extra (the plaintext is exactly what you typed). Direct (P2P) messages follow the same rules. Tag-character `{vcap:...}` markers from earlier test builds are cleaned before display and storage (nothing pins from them). The CLI does not send push-silent envelopes, so the announce is a normal message.
  - **Downgrade resistance**: a pin is never removed; a later v1 message from P does not unpin, and nothing the relay does can. Pins are kept in the encrypted chat store (`v3_peers`; in memory only under `-temp`).
  - **Reflection**: a reflected announce does not pin (prefix check); a reflected v3 does not open at all, because its key is derived from sender and recipient keys.
  - **What old builds see**: the one announce text, once per peer.
- **Content on the wire**: `ENC|<base64 nonce>|<base64 ciphertext+tag>` for every format. Sender, recipient, time, message id and length travel in clear.
- **TL types** (RLDP queries):

```
chat.message from:string to:string content:string timestamp:long message_id:int256 = chat.Message
chat.response success:bool message:string message_id:int256 = chat.Response
chat.message_history_size_request from:string peer_key:string message_id:int256 = chat.MessageHistorySizeRequest
chat.message_history_size_response success:bool message_count:int total_size:int message_id:int256 = chat.MessageHistorySizeResponse
chat.message_history_request from:string peer_key:string message_id:int256 = chat.MessageHistoryRequest
chat.message_history_response success:bool messages:string message_id:int256 = chat.MessageHistoryResponse
```

- **Presence** (`/online <key>`), the same messages the app uses:

```
presence.subscribe owner_pub_key:string peer_pub_keys:string query_id:int256 = presence.Subscribe
presence.subscribeResponse success:bool statuses:string seq:long query_id:int256 = presence.SubscribeResponse
presence.update pub_key:string online:bool last_seen:long seq:long query_id:int256 = presence.Update
presence.updateAck success:bool query_id:int256 = presence.UpdateAck
```

  `peer_pub_keys` is the one key asked about (comma-separated in general; it replaces the previous watch list); `statuses` is `pubkey|1or0|last_seen_unix,…`, or the reason when `success` is false. Answer up to 1 MB, 10 s timeout. Pushed `presence.update`s are shown and acknowledged with `presence.updateAck`.
- **Server commands** are `chat.message` with `to = "server"` and content `/register` or `/disconnect`. The relay sends `from = "server"`, content `/server_shutdown` before it stops.
- **History**: size request (answer up to 1 KB), then history request with an answer buffer of `total_size + 1 KB`; `messages` is a JSON array of `{from, to, content, timestamp, message_id}`.
- Weaknesses of this design (reflection, replay, unauthenticated time; no forward secrecy) and the proposed v2: [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md).

## Tests

```sh
GOPROXY=off nice -n 19 go test -count=1 .      # unit tests + offline scenarios, no network: 108 tests (190 with subtests)
```

| File | What it covers |
|---|---|
| `main_test.go` | Identity files (create, 0600, reload, temp mode, corrupt file), Ed25519→X25519 (public and private paths agree, bad keys), encrypt/decrypt (recipient, sender, outsider, tampered ciphertext/tag/nonce, truncated), `ENC\|nonce\|ciphertext` parsing, TL and JSON (de)serialization, command parsing. |
| `client_test.go` | Relay behaviour through a fake transport (`relayTransport`, the part of `*rldp.RLDP` the client uses): what goes on the wire, invalid keys send nothing, `/history` flow and errors, incoming messages are acknowledged. |
| `cli_test.go` | `/register` answers (accepted, refused, one client per IP, network error), `exit`/disconnect, ping, `SaveKeys`/`LoadKey` and file modes, the exact screen lines for incoming messages and `/history`, DHT config errors, the shipped `config.json`, the relay address choice (`-addr`, DHT, default relay, reconnect), a bad relay key. Regression tests for two crashes (see [Known issues](#known-issues-and-limits)). |
| `bot_test.go` | [Bot mode](#bot-mode-your-own-ai-on-viper) with an `httptest` fake of the OpenAI-compatible API on the in-memory relay: two bots talk and stop at `-turns`, `-to` filter, Harmony markup, model server errors, persona comments. No model is run. |
| `tui_wallet_test.go` | the `/` palette (filter, Tab/Enter), the Wallet window (confirm needs `y`, activate, inline errors, send without blocking), `/wallet send` in a chat makes no relay query and no chat line, `/p2p` uses the chat's person, profile shows the wallet address, a `viper_chats.json` in the existing format loads. |
| `tui_test.go` | [TUI](#two-modes): mode choice (terminal, pipe, `-plain`, `-bot`), chat file (0600, reload, `-temp` writes nothing, a broken file kept aside), the screen model driven by key presses: Saved Messages first, New Chat (bad key refused), delivery marks, offline send, unread counts, overlays, presence subscribe and pushes, stored chats shown after a restart, the screen fits 60×16…200×50 exactly. |
| `scenario_test.go` | [User scenarios](#user-scenarios) end to end on an in-memory relay. |
| `vuln_test.go` | Protocol findings ([SECURITY-FINDINGS.md](SECURITY-FINDINGS.md)): reflection (rejected under `-enc v3`, still opens under v1), replay (rejected by the seen-set), and the expected-vuln unauthenticated time (passes while the weakness exists). |
| `record_test.go` | The compatibility gate with the app: golden vectors (fixed keys and random stream → CLI and the verbatim app copy in `internal/appref` seal byte-identical v1/v2/v3 boxes, pinned), CLI seals → app opens and app seals → CLI opens for v1/v2/v3 (recipient, sender reopen, outsider, tamper, note to self, reflection), the marker-byte fall-through, v3 on the real send path, `-enc`. |
| `seen_test.go` | The replay seen-set: persists across a restart, keyed by sender and id, the 30-day window and the 5000 cap, `-temp` writes nothing; `/history` duplicate label. |
| `crosscheck_test.go` | The same cases as the Lean model, through the real crypto; output must equal `lean/crosscheck.expected`. |
| `wallet_test.go` | Wallet: V3R2 address from a fixed seed (pinned, and equal to tonutils-go's), `/wallet` argument parsing, the command registry, send is internal (nothing reaches the relay), last-peer tracking, confirmation refusal, activate (first bouncer, default amount, no bouncer). `wallet_net_test.go`: opt-in live testnet balance (`-tags walletnet`). |
| `integration_test.go` | Opt-in (`-tags integration`), against a real relay, with the [stored peers](#stored-peers-for-real-relay-runs). |
| `relay_peers_test.go` | Opt-in helpers: the stored peers and `TestMakePeers`. |
| `agents_gptoss_test.go` | Opt-in (`-tags gptoss`): [two AI agents](#two-ai-agents-talking-through-viper-gpt-oss-20b). |

Offline tests create identities in memory or in a temp dir; they never reach a server, so they create nothing on the relay.

### Stored peers for real-relay runs

Everything that talks to a real relay (integration tests, the real-relay scenarios, the AI agents over the relay) uses the **same two identities**, `agent-a` and `agent-b`, created once and reused. No run creates a new identity on the relay, and the two only write to each other and to themselves.

```sh
go test -tags integration -run TestMakePeers -v .     # once; prints only the two public keys; no network
```

- Location: `peers/agent-a/` and `peers/agent-b/` in this repo (override with `$VIPER_AGENTS_DIR`). Git ignores everything in `peers/` except its README ([peers/README.md](peers/README.md)), so the keys never get committed. Directory 0700, `client_private.key` 0600, written by the CLI's own key code.
- Loaded if present, created only if missing. A key file that is present but unreadable stops the run instead of being replaced.
- Reset: move a peer aside, never delete it: `mv peers/agent-a peers/agent-a.old`. The next `TestMakePeers` creates a new one.
- Integration tests skip with a hint when the peers are missing; the AI-agent run creates them on its first real-relay run.

### Real relay

One command (creates the stored peers on first run, then runs every flow against the default Viper relay):

```sh
make integration          # = go test -tags integration -count=1 -run 'MakePeers|Integration' -v .
```

Another relay: `VIPER_RELAY_KEY=<hex> VIPER_RELAY_ADDR=host:port make integration`. Without `VIPER_RELAY_ADDR` the address is chosen like the binary does (DHT, then the default relay's known address), once per run.

Result on the production relay, 2026-11-29 (last full run, 130 s; logins the relay left unanswered were retried and then worked):

| Test | Checks | Result |
|---|---|---|
| `TestMakePeers` | creates or reuses agent-a and agent-b | pass |
| `TestIntegrationPeersChat` | agent-a and agent-b online at once; a → b and b → a, each decrypts the other's text | **pass** |
| `TestIntegrationUnicodeAndLongText` | Russian, emoji and a ~9 KB message a → b, exact | **pass** |
| `TestIntegrationSelfAndFriend` | a note to self comes back live, then a message to b arrives | **pass** |
| `TestIntegrationBotsTalk` | two bots (fake model, no real one) talk a ↔ b through the relay, 2 messages each | **pass** |
| `TestIntegrationPresence` | `/online <agent-b>`: `[online] … online now` while b is connected; `[offline] …` after b logs out | **pass** (offline came as `last seen unknown`) |
| `TestIntegrationHistoryBuffer` | diagnostic: logs the history size answer and whether the history query is answered | pass (logs: not answered) |
| `TestIntegrationOfflineRecipient` | b offline, a writes (`Message stored (client … is offline)`), b logs in and gets it | fail: nothing is pushed on login, and `/history` is not answered |
| `TestIntegrationSelfMessageViaRelay` | agent-a writes to itself, then finds it in `/history` | fail: `/history` not answered |

The failures are relay behaviour, not client crashes; they are listed under [Known issues](#known-issues-and-limits). The tests stay as they are: they turn green when the relay does what the client expects.

Environment variables (tests only):

| Variable | Used by | Default |
|---|---|---|
| `VIPER_RELAY_KEY` | integration tests (default: the default relay); AI agents (set = over a real relay, unset = offline) | default relay / offline |
| `VIPER_RELAY_ADDR` | same; also the default of the binary's `-addr` | DHT, then the default relay's address |
| `VIPER_AGENTS_DIR` | stored peers | `<repo>/peers` |
| `VIPER_AGENT_SCENARIO` | AI agents: `meetup`, `support`, `all` | `meetup` |
| `VIPER_AGENT_TURNS` | AI agents: number of messages in total | `6` |
| `VIPER_AGENT_MODEL` | AI agents: Ollama model name | `gpt-oss:20b` |
| `OLLAMA_URL` | AI agents | `http://localhost:11434` |
| `VIPER_AGENT_LOG` | AI agents: write the transcript to this file | unset |

## User scenarios

Runnable, on the real client code (keys, encryption, wire types, incoming-message handler, `/history`). The relay is an in-memory hub in `scenario_test.go`, so they run offline in a second; the hub is not the production relay, and its `/online` text and offline behaviour are the test's own. Each scenario types its commands through the same parser as the prompt.

```sh
go test -count=1 -run Scenario -v .
```

| # | Test | A user… |
|---|---|---|
| S1 | `TestScenarioSavedMessages` | writes `/msg <own key> buy batteries`, sees `[msg] Message to yourself`, finds it in `/history`. The relay stored only ciphertext. |
| S2 | `TestScenarioTwoUsersChat` | Alice and Bob online; Alice writes, Bob sees `[msg] Message from <alice>`, answers; both `/history` views show both lines decrypted (`You:` for your own). |
| S3 | `TestScenarioOfflineRecipient` | writes to Bob while he is offline; after Bob logs in, he finds it in `/history`. |
| S4 | `TestScenarioTypos` | mistypes a key, forgets the text, types an unknown command: each gives its hint and nothing is sent. |
| S5 | `TestScenarioOutsiderCannotRead` | a third user handed the stored message cannot open it. |
| S6 | `TestScenarioLogout` | Bob types `exit`; Alice's next message to him waits on the relay (`recipient offline`). |
| S7 | `TestScenarioLongHistory` | 60 messages; `/history` sizes its buffer and fetches all of them. |
| S8 | `TestScenarioBackupRestoreIdentity` | copies `client_private.key` and `client_key.txt` to another folder: same identity there, and reads what Bob wrote meanwhile. |
| S9 | `TestScenarioUnicodeAndLongText` | writes Russian with emoji and a 39 KB message: both arrive exactly, live and in `/history`. |
| S10 | `TestScenarioTextLooksLikeWireFormat` | writes `ENC\|not\|encrypted`, `a\|b\|c`, `ENC\|`, `\|`: the receiver shows exactly that text (no mis-parse). |
| S11 | `TestScenarioThreeUsers` | Alice writes Bob and Carol: each history holds only its own pair; Carol cannot open Alice → Bob. |
| S12 | `TestScenarioOfflineMessagesInOrder` | three messages while Bob is offline: after login `/history` shows them in the order sent. |
| S13 | `TestScenarioRelayShutdownNotice` | the relay announces a shutdown: `[warn] Relay server is shutting down...`, acknowledged. |
| S14 | `TestScenarioReconnectAfterRelayRestart` | the relay restarts and forgets Bob: messages wait; after Bob registers again (what the keepalive does after reconnecting) they arrive live again. The network reconnect itself is not exercised. |
| S15 | `TestScenarioWrongRelayKey` | starts with a malformed relay key (clear error), or a well-formed key nobody runs (DHT hint). |
| S16 | `TestScenarioSelfAndFriendInterleaved` | notes to self and messages to a friend, interleaved: each `/history` holds only its own conversation, in order. |
| — | `TestBotsTalk` (bot_test.go) | two bots with a fake model talk through the relay and stop at `-turns`. |

Identity scenarios (first start creates and saves a key, the next start loads it, `-temp` writes nothing, a corrupt key is replaced) are `TestKeysGenerateSaveLoad`, `TestKeysTempModeWritesNothing`, `TestKeysCorruptFileIsReplaced` and `TestSaveKeysAndLoadKey`.

The same flows against the real relay: [Real relay](#real-relay).

By hand, two terminals, two identities (each in its own folder, so the key files do not collide):

```sh
mkdir -p ~/viper-alice ~/viper-bob
cd ~/viper-alice && ~/viper-cli/viper-cli -addr 167.235.52.199:3478     # terminal 1
cd ~/viper-bob && ~/viper-cli/viper-cli -addr 167.235.52.199:3478       # terminal 2
# alice> /msg <bob's "Your public key"> hi      bob sees: [msg] Message from <alice>: hi (decrypted)
# bob>   /msg <alice's key> hi back             alice sees: [msg] Message from <bob>: hi back (decrypted)
```

## Two AI agents talking through Viper (gpt-oss-20b)

`agents_gptoss_test.go`: two gpt-oss-20b personas, each driving its own viper-cli identity, write to each other. Every turn goes through the real client: `SendMessage` encrypts it, the relay routes it, the other side's incoming-message handler decrypts it, and the decrypted text is what the other model reads next. The test fails if a message arrives changed, if the relay saw plaintext, or (offline) if `/history` on either side lacks a message.

Scenarios (`VIPER_AGENT_SCENARIO`):

- `meetup` — Ana and Ben, hiking with no mobile signal, agree on a place and time to meet.
- `support` — a new user asks an experienced one how to write to yourself and read history; the expert knows only the real commands.

```sh
# offline: in-memory relay, in-memory keys (nothing reaches a server)
~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh shared \
  go test -tags gptoss -count=1 -timeout 60m -run TestAgents -v . < /dev/null

# full run, both scenarios, 12 messages each, transcript to a file
VIPER_AGENT_SCENARIO=all VIPER_AGENT_TURNS=12 VIPER_AGENT_LOG=/tmp/agents.txt \
  ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh shared \
  go test -tags gptoss -count=1 -timeout 120m -run TestAgents -v . < /dev/null

# over the real relay, as the stored peers agent-a and agent-b
VIPER_RELAY_KEY=76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502 VIPER_RELAY_ADDR=167.235.52.199:3478 \
  ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh shared \
  go test -tags gptoss -count=1 -timeout 60m -run TestAgents -v . < /dev/null
```

Requests go to Ollama `/api/chat` one at a time, with `think: low`, `num_ctx 16384` and `keep_alive 10m` (the same options as the other job that keeps gpt-oss loaded on this Mac, so Ollama does not reload the model). Over the real relay `/history` is not checked: the stored peers' history holds earlier runs, and see the known issue below.

Smoke run (offline, `meetup`, 3 messages, 2026-11-29):

```
[1] A -> B (54s): Hey Ben, are you still up for meeting tomorrow?We should keep within 3 sentences.Let's meet at the old oak tree on the ridge, 3:00 pm. Let me know if that works.
[2] B -> A (5s): Hey Ana, I'm free after 2 pm but I'd rather stay at the lake shelter tomorrow. The old oak tree at 3 pm won't work for me. Can we meet by the lake instead?
[3] A -> B (8s): Sure, the lake shelter works. How about 2:30 pm by the dock? Let me know if that's good.
--- PASS: TestAgentsTalkThroughViper/meetup (67.18s)
```

(The first turn includes the model's own note "We should keep within 3 sentences": gpt-oss sometimes leaks its plan into the answer at `think: low`.)

## Known issues and limits

Fixed in this branch, each proven by a failing test first:

- `/history` crashed (`slice bounds out of range [:8]`) when the relay returned a sender shorter than 8 characters. Test: `TestHistoryShortSenderDoesNotPanic`.
- A second `Connect` in the same process panicked (`tl object has already been registered`): the wire types were registered on every connect. This made the integration test crash before it reached the relay. Test: `TestRegisterTLTwiceDoesNotPanic`.
- The binary could not reach the production relay: the address came only from the DHT, which has no entry for it, and the fallback was `127.0.0.1:9000`. Now `-addr`, and the default relay's known address when the DHT fails. Tests: `TestResolveRelayAddr`, `TestScenarioWrongRelayKey`.
- Reconnect after a failed DHT lookup went to a hard-coded private address `172.20.10.15:9000`; now it reuses the address that worked (or `-addr`). Test: `TestReconnectAddr`.
- A relay key of the wrong length was accepted at start. Test: `TestNewClientRelayRejectsBadRelayKey`.
- The usage text named the old path `go run clientRelay/main.go`.

Open, on the production relay (2026-11-29, see [Real relay](#real-relay)); the relay code is not in this repo, so the causes are not checked:

- **`/history` is not answered**: the size request is (e.g. `[info] History size: 8 messages, ~3101 bytes`), the messages never come; the client prints `response deadline exceeded` after its timeout. Same with the client's buffer and with 1 MB (`TestIntegrationHistoryBuffer`).
- **After a failed `/history` the session can break** (seen in a live run of agent-a and agent-b, build 57b8a52): the keepalive then loops (`Gateway ping failed`, `Failed to re-register`), a later send failed with `deadline exceeded`, and the peer's reply never arrived; restarting both clients restored delivery. Both clients were on one IP; whether the relay stalls per IP is not verified, and no unit test reproduces it (it needs the real transport). Workaround: do not use `/history` on the production relay; if delivery stops, restart the client.
- **Presence has no last-seen time**: `/online <key>` for a user who logged out seconds ago gives `last_seen 0`, shown as `offline, last seen unknown`.
- **Messages to an offline user** are stored (`Message stored (client … is offline)`) but not pushed when the user logs in; with `/history` down they cannot be read.
- **`/register` sometimes gets no answer** (5 s timeout) when the same key logs in again a few seconds after it logged out. Starting again works; the real-relay tests retry a login up to 3 times.

Open, client:

- `Disconnect` closes the connection but not the ADNL gateway; logging in again with the same key in the same process then hangs on `/register` (the tests close the gateway themselves).
- The keepalive ticker is global: with two clients in one process only the first one gets it.
- `relay_server_key.txt` (`keyFile`) is declared and never used.
- A corrupt `client_private.key` is replaced by a new identity without asking.
- Protocol weaknesses and their status (reflection: fixed under `-enc v3`; replay: fixed by the seen-set; unauthenticated time: open; recipient-side forward secrecy: open): [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md).

## Lean

`lean/` is a small formal model of the CLI's protocol logic (core Lean 4.34, no Mathlib): identity = key pair and its reload, who can open a sealed message (recipient and sender, never an outsider), tamper → reject, what the relay sees, what `/history` shows. It models the logic, not the cryptography. Theorems also state what does NOT follow: encrypted ≠ metadata or size hidden, same name ≠ same key, history = whatever the relay returns. Each theorem names the Go test that checks the same rule.

```sh
cd lean && ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh build lake build < /dev/null
```

The header of `Protocol.lean` lists what is outside the model (crypto assumptions, key schedules and byte formats, nonce reuse under v1, the seen-set bounds). v1 (`sealFor`) and v3 (`sealFS`) are modelled at the level of who can open a message; v2 is not (the CLI never sends it). `reflection` (v1) and `ts_not_authenticated` state weaknesses that remain; `reflection_rejected_v3`, `replay_rejected` and `forged_copy_does_not_block` state the fixes (see SECURITY-FINDINGS.md).

### proofmap: every theorem tied to the Go tests

`lean/proofmap.py` checks that the Lean model and the Go code say the same thing. Run it after any change to `main.go`, the tests or `lean/`:

```sh
python3 -I lean/proofmap.py --strict             # what CI should run: exit 0 only if everything below holds
python3 -I lean/proofmap.py --md lean/PROOFMAP.md # same, and regenerate the theorem → test table (commit it)
```

What it checks in one run (Go via `go test -json`, Lean via `lake`, no network):
1. **Proved**: every theorem in `lean/ViperCli/Protocol.lean` compiles and uses no `sorry` (`#print axioms`).
2. **Tested**: every Go test a theorem names exists and passes under exactly that name, subtests included.
3. **Same answers**: the shared cases give the same output in Lean (`CrossCheck.lean`), in the file `crosscheck.expected` and in Go (`TestCrossCheckLean`).
4. **Nothing loose** (`--strict`): every theorem names at least one Go test, and every Go test is either named by a theorem or listed under «Go tests outside the model» in the `Protocol.lean` header with a reason.

Output, when all is well:

```
proofmap: 29 theorems, 29 linked to 42 Go (sub)tests, 13 shared cases; 0 problems, 0 warnings
  outside the model (stated in Protocol.lean): 40 — TestParseCommand, TestEncryptFreshNonce, …
```

Each problem is one line saying what broke, e.g. `lean: corrupt_key_replaced: sorry`, `link: identity_stable → TestKeysGenerateSaveLoad: fail`, `coverage: Go test TestFoo is neither linked to a theorem nor listed as outside the model`.

**How to link.** Put the Go test name in backticks in the theorem's doc comment:

```lean
/-- An invalid key sends nothing at all. Go: `TestSendMessageBadKeySendsNothing`, `TestHexToPublicKey`. -/
theorem invalid_key_sends_nothing (s : Identity) (m : String) (ts : Nat) : sendTo none s m ts = [] := rfl
```

- **New Go test for a rule the model has** → name it in that theorem's doc comment.
- **New rule** → add a definition and a theorem to `Protocol.lean`, and a Go test that checks the same rule on the real code.
- **Go test the model should not cover** (formats, input parsing, crypto assumptions) → add a line `` - `TestName` — why `` to «Go tests outside the model» in the `Protocol.lean` header.
- **Shared case** → add it to `cases` in `CrossCheck.lean` and to `TestCrossCheckLean`, then update `crosscheck.expected`.

The current table: [lean/PROOFMAP.md](lean/PROOFMAP.md). Checked that it catches breakage: a `sorry` in a proof and a misspelt test name are both reported. `lean/crosscheck.py` still works and runs proofmap.

## Local AI (cs-warrior project)

viper-cli is registered as the cs-warrior project `viper-cli` (`~/Desktop/viper/cs-trainer/projects/viper-cli`), so the local gpt-oss-20b is tested on this repo without weight training. Plugin `crypto-protocol` covers `main.go` and the tests; its checks are these Go tests (Python wrapper) and the Lean model above. The project pins a commit and only ever works on a `git archive` copy: the repo itself is read-only for it. The exact commands (draft context, propose tasks, freeze, run, transfer) are in `projects/viper-cli/NEXT.md` there; results land in `RESULTS.md` next to it.
