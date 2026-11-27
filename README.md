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
- `integration_test.go` — opt-in, against a real relay, temporary keys only:
  `VIPER_RELAY_KEY=<relay pubkey hex> [VIPER_RELAY_ADDR=host:port] go test -tags integration -run Integration -v .`

## Lean

`lean/` is a small formal model of the CLI's protocol logic (core Lean 4.34, no Mathlib): identity = key pair and its reload, who can open a sealed message (recipient and sender, never an outsider), tamper → reject, what the relay sees, what `/history` shows. It models the logic, not the cryptography. Theorems also state what does NOT follow: encrypted ≠ metadata or size hidden, same name ≠ same key, history = whatever the relay returns. Each theorem names the Go test that checks the same rule.

```sh
cd lean && ~/.claude/skills/viper-skill/scripts/model-locks/with-lock.sh build lake build < /dev/null
```

## Local AI (cs-warrior project)

viper-cli is registered as the cs-warrior project `viper-cli` (`~/Desktop/viper/cs-trainer/projects/viper-cli`), so the local gpt-oss-20b is tested on this repo without weight training. Plugin `crypto-protocol` covers `main.go` and the tests; its checks are these Go tests (Python wrapper) and the Lean model above. The project pins a commit and only ever works on a `git archive` copy: the repo itself is read-only for it. The exact commands (draft context, propose tasks, freeze, run, transfer) are in `projects/viper-cli/NEXT.md` there; results land in `RESULTS.md` next to it.
