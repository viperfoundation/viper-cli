# viper-cli

Terminal client for Viper: Ed25519 identity, end-to-end encrypted chat with other Viper users through the relay (ADNL/RLDP, QUIC over TON), local history.

Moved here from `viper-private/clientRelay` with its full git history (`git subtree split -P clientRelay`, 25 commits). The relay server, the macOS/iOS bridge and the App Store keys stay in viper-private.

```sh
go build -o viper-cli .
./viper-cli            # interactive: /msg <pubkey> <text>, /history <pubkey>
```

`config.json` is the public TON global network config (DHT static nodes). The client key is created on first run and saved locally with owner-only permissions; never commit it.
