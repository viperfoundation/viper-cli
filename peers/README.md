# Test peers (local only, never committed)

The two fixed test identities every relay test and scenario uses, so the relay does not collect a new identity per run:

```
peers/agent-a/   client_private.key, client_key.txt
peers/agent-b/   client_private.key, client_key.txt
```

Everything in this folder except this README is ignored by git (`.gitignore`). viper-cli writes the key files on first
start (owner-only permissions) when run from that folder; later runs load the same keys. To start over, move a folder
aside (`mv peers/agent-a peers/agent-a.old`), do not delete it.
