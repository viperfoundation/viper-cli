# viper-cli

Terminal client for Viper. It gives you an Ed25519 identity and end-to-end encrypted chat with other Viper users through the Viper relay (ADNL/RLDP, QUIC over TON). There is no local message store: `/history` fetches the conversation from the relay.

Moved here from `viper-private/clientRelay` with its full git history (`git subtree split -P clientRelay`, 25 commits). The relay server, the macOS/iOS bridge and the App Store keys stay in viper-private.

- [Quick start](#quick-start) · [Build](#build) · [Running](#running) · [Commands](#commands) · [Files](#files-and-identity)
- [Protocol](#protocol) · [Tests](#tests) · [User scenarios](#user-scenarios) · [Two AI agents (gpt-oss-20b)](#two-ai-agents-talking-through-viper-gpt-oss-20b) · [Known issues](#known-issues-and-limits)
- [Lean](#lean) · [Local AI](#local-ai-cs-warrior-project)

A step-by-step run on the production relay with screenshots (Russian): [docs/report-2026-11-29/REPORT.html](docs/report-2026-11-29/REPORT.html).

## Quick start

```sh
export PATH=~/sdk/go/bin:$PATH
go build -o viper-cli .
./viper-cli -temp 76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502   # throwaway identity
> /online
> /msg <your public key> note to self
> /history <your public key>
> exit
```

`76ecf2b0…d502` is the public key of the default Viper relay (the one the app uses). It is a public value, not a secret.

Caveat (checked 2026-11-29): the binary finds the relay only through the TON DHT, and the DHT lookup for this key failed (`relay server address not found in DHT after all attempts`). The binary then falls back to `127.0.0.1:9000`, so against the production relay it does not connect today. The tests reach the same relay directly with `VIPER_RELAY_ADDR=167.235.52.199:3478`; see [Known issues](#known-issues-and-limits).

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
viper-cli [-temp] <relay_public_key_hex>
```

| Argument / flag | Meaning |
|---|---|
| `<relay_public_key_hex>` | Ed25519 public key of the relay, 64 hex chars. Required; without it the usage text is printed and the exit code is 1. |
| `-temp` | Use a fresh in-memory identity: nothing is read from or written to disk. Without it the identity in the current directory is loaded or created (see [Files](#files-and-identity)). |

There are no other flags and no environment variables in the binary. What happens at start:

1. Load or create the identity (or a temporary one with `-temp`) and derive its X25519 encryption key.
2. Find the relay's address in the TON DHT by its key (`config.json` from the **current directory**, 3 attempts, 30 s overall). If that fails, it falls back to `127.0.0.1:9000` (a relay on this machine). The address cannot be given on the command line; tests take it from `VIPER_RELAY_ADDR`.
3. Connect and send `/register`. If the relay answers that the IP address is already in use, the client prints `🚫 CONNECTION REJECTED` with hints and exits with code 1 (the relay may allow one client per IP).
4. Without `-temp`, save the keys again (`✅ Client keys saved to client_key.txt and client_private.key`).
5. Print `✅ Connected to relay server`, `Your public key: <hex>` (give this to the people who should write to you), the command list, and the `> ` prompt.

While running, the client pings the relay every 5 s, and a second keepalive pings every 10 s; when that ping fails it reconnects (DHT lookup again, fallback `172.20.10.15:9000`) and registers again. Ctrl-C or SIGTERM sends `/disconnect` and exits with code 0.

## Commands

The input line is trimmed, then matched. Commands are case-sensitive.

| Command | What it does | Output |
|---|---|---|
| `/msg <public_key> <text>` | Encrypts `<text>` for the owner of `<public_key>` and sends it through the relay. Everything after the second space is the text, spaces included. Your own key sends to yourself ("saved messages"). Sending runs in the background; the prompt comes back at once. | `✅ <relay answer> (encrypted 🔒)`, or `❌ <relay answer>` if the relay refused, or `⚠️ Failed to send message: …` on a network error. A key that is not hex or not a valid Ed25519 point gives `⚠️ failed to parse target public key…` / `⚠️ failed to derive X25519 key…`, and nothing is sent. |
| `/msg <public_key>` | No text. | `⚠️ Usage: /msg <public_key> <text>` |
| `/history <public_key>` | Asks the relay how big the conversation with that key is, then fetches it and decrypts every message it can (yours and theirs). | `📏 History size: N messages, ~B bytes`, `📜 Successfully fetched N messages from history`, then one line per message: `📤 [YYYY-MM-DD hh:mm:ss] You: <text>` or `📥 [time] <first 8 hex chars>...: <text>`. A message that cannot be decrypted is shown as it arrived (`ENC|…`); one whose sender key is not a valid Ed25519 point is skipped. The relay's timestamps are shown in local time. |
| `/online` | Asks the relay for its list of connected clients. | `🌐 <relay answer>` or `⚠️ Failed to get online clients: …` |
| `exit` | Sends `/disconnect`, closes the connection and exits. | `Disconnected from relay server` |
| anything else | Including an empty line, `/msg` alone, `/history` alone, `/MSG`. | `⚠️ Unknown command. Use /msg, /history, or /online` |

Messages that arrive while you type are printed as they come:

- `📩 Message from <sender public key>: <text> 🔓` (🔓 = decrypted), or `📩 Message to yourself: <text> 🔓`;
- if it cannot be opened, the raw content plus a reason, e.g. `[⚠️ Decryption failed: cipher: message authentication failed]`;
- a plain (not `ENC|`) message is shown as is;
- `⚠️ Relay server is shutting down...` when the relay announces a shutdown.

Every incoming message is acknowledged to the relay. Diagnostic lines go to stderr (`log`) and include public keys and derived X25519 public keys; `/history` also prints each decrypted text on a `🔓 Successfully decrypted history message:` line.

## Files and identity

All files are read from and written to the **current directory**.

| File | Content | Mode |
|---|---|---|
| `client_private.key` | Ed25519 private key, 128 hex chars. This is the identity. | 0600 |
| `client_key.txt` | Ed25519 public key, 64 hex chars (what `Your public key:` prints). | 0644 |
| `config.json` | Public TON global network config; only its DHT static nodes are used, to find the relay. In the repo. | — |

- First start without `-temp`: a new identity is created and saved. Later starts load the same identity.
- If `client_private.key` exists but is not 128 hex chars, it is **silently replaced** by a new identity (old one lost). Keep a copy.
- `-temp` never touches these files.
- `.gitignore` excludes `*.key`, `*_key.txt` and `.env`, so running the CLI inside the repo does not stage keys. Never commit them.

## Protocol

What the client sends and expects; the relay is in viper-private.

- **Identity**: Ed25519 key pair. The ADNL connection to the relay uses the same key.
- **Encryption**: Ed25519 keys converted to X25519 (private: SHA-512 of the seed, clamped; public: Edwards → Montgomery). Key = SHA-256(X25519(my private, peer public)). AES-256-GCM, random 12-byte nonce, no associated data. Both directions of a pair use the same key, so you can read your own sent messages in `/history`.
- **Content on the wire**: `ENC|<base64 nonce>|<base64 ciphertext+tag>`. Sender, recipient, time, message id and length travel in clear.
- **TL types** (RLDP queries):

```
chat.message from:string to:string content:string timestamp:long message_id:int256 = chat.Message
chat.response success:bool message:string message_id:int256 = chat.Response
chat.message_history_size_request from:string peer_key:string message_id:int256 = chat.MessageHistorySizeRequest
chat.message_history_size_response success:bool message_count:int total_size:int message_id:int256 = chat.MessageHistorySizeResponse
chat.message_history_request from:string peer_key:string message_id:int256 = chat.MessageHistoryRequest
chat.message_history_response success:bool messages:string message_id:int256 = chat.MessageHistoryResponse
```

- **Server commands** are `chat.message` with `to = "server"` and content `/register`, `/list` or `/disconnect`. The relay sends `from = "server"`, content `/server_shutdown` before it stops.
- **History**: size request (answer up to 1 KB), then history request with an answer buffer of `total_size + 1 KB`; `messages` is a JSON array of `{from, to, content, timestamp, message_id}`.
- Weaknesses of this design (reflection, replay, unauthenticated time; no forward secrecy) and the proposed v2: [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md).

## Tests

```sh
GOPROXY=off nice -n 19 go test -count=1 .      # unit tests + offline scenarios, no network: 41 tests (87 with subtests)
```

| File | What it covers |
|---|---|
| `main_test.go` | Identity files (create, 0600, reload, temp mode, corrupt file), Ed25519→X25519 (public and private paths agree, bad keys), encrypt/decrypt (recipient, sender, outsider, tampered ciphertext/tag/nonce, truncated), `ENC\|nonce\|ciphertext` parsing, TL and JSON (de)serialization, command parsing. |
| `client_test.go` | Relay behaviour through a fake transport (`relayTransport`, the part of `*rldp.RLDP` the client uses): what goes on the wire, invalid keys send nothing, `/history` flow and errors, incoming messages are acknowledged. |
| `cli_test.go` | `/online`, `/register` answers (accepted, refused, one client per IP, network error), `exit`/disconnect, ping, `SaveKeys`/`LoadKey` and file modes, the exact screen lines for incoming messages and `/history`, DHT config errors, the shipped `config.json`. Regression tests for two crashes (see [Known issues](#known-issues-and-limits)). |
| `scenario_test.go` | [User scenarios](#user-scenarios) end to end on an in-memory relay. |
| `vuln_test.go` | Expected-vuln tests: pass while a known protocol weakness exists (reflection, replay, unauthenticated time), fail once it is fixed. Findings and the proposed fix: [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md). |
| `crosscheck_test.go` | The same cases as the Lean model, through the real crypto; output must equal `lean/crosscheck.expected`. |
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

```sh
export VIPER_RELAY_KEY=76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502   # default Viper relay, public
export VIPER_RELAY_ADDR=167.235.52.199:3478            # optional; without it the DHT is asked
go test -tags integration -count=1 -run Integration -v .
```

| Test | Checks |
|---|---|
| `TestIntegrationSelfMessageViaRelay` | agent-a writes to itself, then finds the text in `/history`. |
| `TestIntegrationPeersChat` | agent-a and agent-b online at once; a → b and b → a, each decrypts the other's text. |
| `TestIntegrationHistoryBuffer` | Diagnostic: the history size answer, then the history query with the client's buffer and with 1 MB. |

Environment variables (tests only):

| Variable | Used by | Default |
|---|---|---|
| `VIPER_RELAY_KEY` | integration tests; AI agents over a real relay | unset = skip / offline |
| `VIPER_RELAY_ADDR` | same | DHT lookup |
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
| S1 | `TestScenarioSavedMessages` | writes `/msg <own key> buy batteries`, sees `📩 Message to yourself`, finds it in `/history`. The relay stored only ciphertext. |
| S2 | `TestScenarioTwoUsersChat` | Alice and Bob: `/online` lists both; Alice writes, Bob sees `📩 Message from <alice>`, answers; both `/history` views show both lines decrypted (`You:` for your own). |
| S3 | `TestScenarioOfflineRecipient` | writes to Bob while he is offline; after Bob logs in, he finds it in `/history`. |
| S4 | `TestScenarioTypos` | mistypes a key, forgets the text, types an unknown command: each gives its hint and nothing is sent. |
| S5 | `TestScenarioOutsiderCannotRead` | a third user handed the stored message cannot open it. |
| S6 | `TestScenarioLogout` | Bob types `exit`; Alice's `/online` no longer lists him. |
| S7 | `TestScenarioLongHistory` | 60 messages; `/history` sizes its buffer and fetches all of them. |

Identity scenarios (first start creates and saves a key, the next start loads it, `-temp` writes nothing, a corrupt key is replaced) are `TestKeysGenerateSaveLoad`, `TestKeysTempModeWritesNothing`, `TestKeysCorruptFileIsReplaced` and `TestSaveKeysAndLoadKey`.

The same against the real relay with the stored peers: `TestIntegrationPeersChat` (S2 without `/online`) and `TestIntegrationSelfMessageViaRelay` (S1).

By hand, two terminals, two identities (each in its own directory, so the key files do not collide). This needs a relay the binary can find (in the DHT, or on `127.0.0.1:9000`); see the caveat in [Quick start](#quick-start):

```sh
mkdir -p /tmp/alice /tmp/bob
(cd /tmp/alice && cp ~/Desktop/viper-cli/config.json . && ~/Desktop/viper-cli/viper-cli 76ecf2b069c88b2f23db78e01c394f1dee91d76d943c98896e6cd87ce814d502)
# terminal 2: the same in /tmp/bob
# alice> /msg <bob's "Your public key"> hi      bob sees: 📩 Message from <alice>: hi 🔓
# bob>   /history <alice's key>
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

Open:

- **`/history` times out against the production relay** (2026-11-29, relay `76ecf2b0…`): the size request is answered (e.g. `2 messages, 731 bytes`), the history request is not, both with the client's buffer and with a 1 MB buffer (`TestIntegrationHistoryBuffer`). So `TestIntegrationSelfMessageViaRelay` fails. The cause is on the relay side or in a protocol change there; not checked (the relay code is not in this repo).
- **The binary cannot reach the production relay**: the relay address cannot be set on the command line (DHT, else `127.0.0.1:9000`), and on 2026-11-29 the DHT lookup for `76ecf2b0…` found nothing (`TestIntegrationPeersChat` without `VIPER_RELAY_ADDR` fails at the lookup; with the address it passes). A `-addr host:port` flag would fix it; not added (product change, founder decision). The reconnect path falls back to a different hard-coded address, `172.20.10.15:9000`.
- `Disconnect` closes the connection but not the ADNL gateway; logging in again with the same key in the same process then hangs on `/register` (the tests close the gateway themselves).
- The keepalive ticker is global: with two clients in one process only the first one gets it.
- `/online` accepts an answer of at most 1 KB; a long list of clients fails.
- The usage text still says `go run clientRelay/main.go` (the old path); `relay_server_key.txt` (`keyFile`) is declared and never used.
- A corrupt `client_private.key` is replaced by a new identity without asking.
- Protocol weaknesses (reflection, replay, unauthenticated time, static key per pair, no forward secrecy): [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md).

## Lean

`lean/` is a small formal model of the CLI's protocol logic (core Lean 4.34, no Mathlib): identity = key pair and its reload, who can open a sealed message (recipient and sender, never an outsider), tamper → reject, what the relay sees, what `/history` shows. It models the logic, not the cryptography. Theorems also state what does NOT follow: encrypted ≠ metadata or size hidden, same name ≠ same key, history = whatever the relay returns. Each theorem names the Go test that checks the same rule.

```sh
cd lean && ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh build lake build < /dev/null
```

The header of `Protocol.lean` lists what is outside the model (crypto assumptions, nonce reuse with a static key, no forward secrecy). The theorems `reflection`, `replay_opens` and `ts_not_authenticated` state real protocol weaknesses (see SECURITY-FINDINGS.md).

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
proofmap: 22 theorems, 22 linked to 31 Go (sub)tests, 13 shared cases; 0 problems, 0 warnings
  outside the model (stated in Protocol.lean): 20 — TestParseCommand, TestEncryptFreshNonce, …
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
