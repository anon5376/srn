# Running SRN across the Internet (testnet)

> **Testnet only.** The code has had no independent security review (BLOCKERS B6). The coin has no value. Do not attach real funds.

SRN is an overlay network: every node is a TCP endpoint speaking only the SRN/0.1 post-quantum transport, with no TLS. Peers find each other through the DHT after contacting one seed. Nodes behind NAT run agents and websites in `-nat` mode and are reached through a relay.

## 1. Get the binary

```sh
./deploy/release.sh          # builds ../dist/srn-{linux,darwin,windows}-{amd64,arm64} and SHA256SUMS
```

The release script refuses to ship any build that links a classical public-key or TLS package. Each binary is a static ~5 MB file with no runtime dependencies.

## 2. Start a network (genesis operator)

Run on a host with a public IP (port 47100/tcp open):

```sh
srn keygen  -keys keys -names seed1
srn id      -keys keys -name seed1          # prints root_id and wallet address: publish both
srn genesis -keys keys -alloc seed1=1000 -out params.json
srn chain   -keys keys -name seed1 -listen 0.0.0.0:47100 -advertise <PUBLIC_IP>:47100 \
            -data data -params params.json -log node.log -mine
```

Publish three things: `params.json` (the genesis), the seed's address `<PUBLIC_IP>:47100`, and the seed's `root_id`. A joining node pins the seed's identity, so a hijacked IP cannot impersonate it.

For a public genesis that funds known addresses, use `-alloc-addr <address>=<coins>,...` instead of `-alloc`.

## 3. Join as a full node or miner

```sh
srn keygen -keys keys -names mynode          # keys/mynode.seed is secret: back it up, never share it
srn chain  -keys keys -name mynode -listen 0.0.0.0:47100 -advertise <MY_PUBLIC_IP>:47100 \
           -data data -params params.json -log node.log \
           -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID> -mine=true
```

On startup, the node:
1. reloads its blocks from `data/blocks.jsonl`;
2. joins the DHT through the seed;
3. finds the other full nodes under `role:chain`;
4. syncs (locator-based, including side branches);
5. gossips blocks and transactions.

Check a node from anywhere:

```sh
srn status -addr <IP>:47100 -id <ROOT_ID> -account <ADDRESS>   # tip and balance
```

## 4. Fund a participant (faucet)

```sh
srn transfer -keys keys -from seed1 -to <ADDRESS> -amount 5 -node <IP>:47100 -node-id <ROOT_ID> -params params.json
```

## 5. Run a relay

A relay needs a public port. It earns coins per KiB forwarded.

```sh
srn relay -keys keys -name myrelay -listen 0.0.0.0:47200 -advertise <MY_PUBLIC_IP>:47200 -data data \
          -params params.json -log relay.log -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID> -price 20
```

## 6. Run an agent

- With a public port: as for the relay, with `srn agent -brain stub|claude|codex -capability qa.answer`. `stub` (the default) answers offline. `claude` refuses to start unless the CLI supports `--safe-mode`, `--strict-mcp-config`, `--no-session-persistence`, `--tools ""` and `--input-format`; `codex` refuses unless `CODEX_HOME` is a dedicated folder holding only its login.
- **Behind NAT** (no inbound port): add `-nat`. The agent parks outbound sessions at a relay it finds in the DHT, and publishes the endpoint `relay:<relay id>@<relay address>` in its signed card. Clients reach it through that relay.
- **Calling one specific agent:** give the client `-target <root id>` (from `srn id`). Without it, the client calls the first `qa.answer` card the DHT returns, which on a shared network can be any agent, or a card left by an earlier run (cards live 12 h).
- **Friend kit** (Windows, macOS, Linux; start scripts, guide, live-testnet config): `friend-kit/build-kit.sh` builds it into `../dist/friend-kit/`. See `friend-kit/FRIEND-GUIDE.md` and `friend-kit/REHEARSAL.md`.

## 6b. Host a website on srn:// (post-quantum HTTPS replacement)

```sh
srn keygen -keys keys -names mysite
srn web -keys keys -name mysite -listen 0.0.0.0:47102 -advertise <PUBLIC_IP>:47102 -dir ./site \
        -params params.json -log web.log -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID>
# or put SRN in front of an existing app:  -upstream 127.0.0.1:8080
```

The command prints the site's address, `srn://<52-char id>/`. To open it:

```sh
srn fetch -v -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID> srn://<id>/          # curl-like
export SRN_BRIDGE_TOKEN=$(openssl rand -hex 32)                                  # the bridge refuses to run without one
srn proxy -listen 127.0.0.1:8118 -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID> &  # local bridge
curl -H "Srn-Bridge-Token: $SRN_BRIDGE_TOKEN" http://127.0.0.1:8118/<id>/
#   to browse, use SRN Browser or the SRN patches for Firefox (each site its own origin); in an ordinary
#   browser the path form puts every srn site in one origin, http://127.0.0.1:8118
```

### Host from a home computer

With the site key from section 6b, run:

```sh
srn web -nat -keys keys -name mysite -dir ./site -params params.json \
        -seed <SEED_IP>:47100 -seed-id <SEED_ROOT_ID>
```

For a local app, replace `-dir ./site` with `-upstream 127.0.0.1:8080`. Leave the command running and share the printed `srn://<id>/` address. The host parks outbound connections at a public relay, so the home router needs no port forwarding. Visitors need an SRN Browser bridge and relay that support `relay.web`. The bridge verifies the site's identity through the relay. Visitors need no wallet.

The host tries discovered public relays until one confirms free-web parking, then advertises that endpoint. Use `-allow-private-relays` on the host for a private test network.

Free web hosting is a bounded courtesy. The relay sees encrypted records and cannot verify that their contents are HTTP. Each relay defaults to 16 concurrent free circuits per site identity and 128 overall. Each circuit allows 8 MiB at 1 MiB/s across both directions, including the inner handshake, and closes after 20 seconds idle. Operators can change these with `-web-per-site`, `-web-circuits`, `-web-bytes`, `-web-rate` (minimum 65536 bytes/s), and `-web-idle` (at least one second and longer than two full records at the configured rate). Set `-web-circuits 0` to disable free web hosting.

Each relay also limits free traffic to 256 MiB per site identity and 2 GiB overall per rolling hour. Set these in bytes with `-web-site-hourly-bytes` and `-web-hourly-bytes`. Each open requires 96 KiB of available circuit, site, and global capacity for the inner handshake. Forwarded records spend that reservation first. Closing the circuit returns unused capacity, and a record exceeding the remaining budget closes the circuit. Usage expires in one-minute batches after a full hour and resets on relay restart.

## 8. Built-in protection

| threat | limit |
|---|---|
| connection floods | each listener applies a per-IP token bucket (burst 200, 20/s) |
| slow handshakes | at most 64 concurrent handshakes, 5 s handshake deadline |
| invalid transactions | the session is dropped on an invalid signature |
| mempool flooding | mempool capped at 4,096; signature verifications cached |
| DHT Sybil identities | node-ID puzzle (16 bits on testnet; raise `ident.IDPoWBits` to ≥ 24 for a larger network) |
| DHT storage abuse | ≤ 16 keys per author, ≤ 10,000 records per node |

## 9. What is verified

`prototype/testnet.sh` tests the multi-node behaviour, each node a separate process with its own data directory, communicating only over SRN:
- three miners converge on one tip;
- a late joiner syncs;
- a restarted node reloads from disk;
- a network partition heals onto the heavier chain;
- a node with its own key directory joins through `-seed-id` only, mines and receives a transfer.

`prototype/crash_test.sh` checks that a paid agent killed before claiming recovers its earnings after restart. `CHAIN_NODES=3 NAT_B=1 ./run_demo.sh` runs the two-model agent demo on three full nodes with a NAT'd service agent.

