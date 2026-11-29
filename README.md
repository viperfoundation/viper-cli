# viper-cli

Terminal client for Viper: Ed25519 identity, end-to-end encrypted chat with other Viper users through the relay (ADNL/RLDP, QUIC over TON). `/history` fetches the conversation from the relay (there is no local message store).

Moved here from `viper-private/clientRelay` with its full git history (`git subtree split -P clientRelay`, 25 commits). The relay server, the macOS/iOS bridge and the App Store keys stay in viper-private.

`config.json` is the public TON global network config (DHT static nodes). The client key is created on first run and saved locally with owner-only permissions; never commit it.

## Build

Go 1.26 (user-local install, no sudo: official tarball from go.dev, checksum checked, unpacked to `~/sdk/go`).

```sh
export PATH=~/sdk/go/bin:$PATH
nice -n 19 go build -o viper-cli .
nice -n 19 go vet .
./viper-cli [-temp] <relay_public_key_hex>   # /msg <pubkey> <text>, /history <pubkey>, /online, exit
```

On the 24 GB Mac with gpt-oss loaded, run builds through the scheduler: `~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh build <cmd> < /dev/null`.

## Tests

```sh
GOPROXY=off nice -n 19 go test -count=1 .      # unit tests, no network
```

- `main_test.go` — identity files (create, 0600, reload, temp mode, corrupt file), Ed25519→X25519 (public and private paths agree, bad keys), encrypt/decrypt (recipient, sender, outsider, tampered ciphertext/tag/nonce, truncated), `ENC|nonce|ciphertext` parsing, TL and JSON (de)serialization, command parsing.
- `client_test.go` — relay behaviour through a fake transport (`relayTransport`, the part of `*rldp.RLDP` the client uses): what goes on the wire, invalid keys send nothing, `/history` flow and errors, incoming messages are acknowledged.
- `vuln_test.go` — expected-vuln tests: pass while a known protocol weakness exists (reflection, replay, unauthenticated time), fail once it is fixed. Findings and the proposed fix: [SECURITY-FINDINGS.md](SECURITY-FINDINGS.md).
- `crosscheck_test.go` — the same cases as the Lean model, through the real crypto; output must equal `lean/crosscheck.expected`.
- `integration_test.go` — opt-in, against a real relay, temporary keys only:
  `VIPER_RELAY_KEY=<relay pubkey hex> [VIPER_RELAY_ADDR=host:port] go test -tags integration -run Integration -v .`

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
proofmap: 22 theorems, 22 linked to 26 Go (sub)tests, 13 shared cases; 0 problems, 0 warnings
  outside the model (stated in Protocol.lean): 5 — TestParseCommand, TestEncryptFreshNonce, …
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
