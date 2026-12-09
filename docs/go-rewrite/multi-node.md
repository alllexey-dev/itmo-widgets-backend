# Multi-node hosting

Target scheme for running Backend on several hosts in different data centers,
agreed on 2026-12-09. The Go port builds in only what the application needs
(see [What the Go port builds in](#what-the-go-port-builds-in)); everything else
is infrastructure that comes after the production cut-over, each piece as its
own change. Measured numbers are in [baseline.md](baseline.md).

## Requirements

- Survive the death of any one node; no hoster is trusted to stay up.
- The home server is the preferred node: lowest latency for most users (Saint
  Petersburg).
- Short network losses never cause a switch.
- A node that lost the cluster steps down by itself.
- Nodes are added and replaced without an app release.
- Port 443 on the VPS nodes is shared with the VPN (Xray REALITY).
- A single host stays the default: development and anyone who wants to run
  Backend deploy it with one `docker compose up` and none of the parts below
  (see [Single host](#single-host)).

## Nodes

Three nodes with the same set of parts; only the node address and its priority
differ. Configuration lives in `srvscripts`.

| Slot | Host | Priority |
|---|---|---|
| `n1` | home server, Saint Petersburg | 1 |
| `n2` | Yandex Cloud, Moscow (`proxy-ru-yc`) | 2 |
| `n3` | Finland (`proxy-exit`) | 3 |

Each node runs: the SNI router on 443 (VPS only), Caddy, Backend, PostgreSQL
under Patroni, etcd, and the AmneziaWG mesh interface.

## Data

- One database with one writable copy. The PostgreSQL primary takes writes;
  the other nodes are streaming replicas that pull WAL over the mesh.
- Patroni decides which node is primary through etcd. All three nodes vote,
  home included: when home goes offline it is cut off from everyone at once and
  ends up in the minority. With a fourth node the number of voters stays odd:
  the fourth node keeps a replica and does not vote.
- Leader key TTL 60 s, so the short drops of the home uplink never cause a
  failover. etcd timeouts are tuned for WAN: heartbeat 300-500 ms, election
  3-5 s.
- `failsafe_mode` is on: when etcd is briefly unavailable but the primary still
  reaches every other node, it stays primary instead of going read-only.
- Replication is asynchronous: a write does not wait for any replica, and any
  node can become primary or replica.
  - Patroni promotes the replica with the highest priority among those within
    `maximum_lag_on_failover` (about 1 MB); a replica that lags more is never
    promoted.
  - The price: on a sudden death of the primary, the last fraction of a second
    of commits that had not reached a replica is lost, and `pg_rewind` drops
    them when the old primary rejoins. A sport attempt whose record was lost
    can be repeated once; the booking already exists in My ITMO, so the repeat
    ends in "already booked" and at worst an extra push.
  - The choice is reversible: `synchronous_mode` is a cluster setting
    (`patronictl edit-config`).
- Backups (restic, nightly) are taken only on the home node, whatever its role.
  While home is down there are no backups; the data lives on two other nodes.

## Backend

- Backend talks only to the PostgreSQL on its own node and never to another
  node's database.
- Backend runs on every node (warm standby). Every few seconds it checks
  `pg_is_in_recovery()` on the local database and tries to take the leader
  lease. It is active only while the local database is primary and it holds the
  lease. No Patroni callbacks start or stop it.
- `GET /api/health` answers 200 only on the active instance and 503 elsewhere;
  the body names the node. Every response carries `X-Node`.

### Leader lease

Patroni answers which database is primary. The lease answers which process does
the background work. They almost always agree; the lease covers the windows
where they do not:

1. A backend learns about a demotion only at its next check, a second or two
   late. A job often acts in the world first (a push, a My ITMO call, an agent
   event) and writes afterwards, so in that window the old and the new instance
   would both act.
2. Two processes on one node (a deploy that starts the new container before the
   old one stops) both see a primary database; Patroni cannot tell them apart.
3. A process that froze (a long pause, a migrated VM) wakes up believing it is
   still active.

The lease is one row `job_leader(id, holder, fencing_token, expires_at)`; all
times come from the database clock (`now()`).

- Take: only when `expires_at < now()`; `fencing_token` goes up by one.
- Renew every 10 s for 30 s, `WHERE holder = me AND fencing_token = my_token`.
  Zero rows means the lease is gone: every job stops at once.
- Self-demotion: when renewal has failed for 20 s (the database is not
  reachable), the instance stops its jobs by its own monotonic clock, before
  anyone else can take the lease at 30 s.
- On SIGTERM: stop jobs, then release with `expires_at = now() WHERE holder =
  me`, so a planned switch hands over without waiting for expiry.
- Jobs check the lease before every action in the world, not only before
  writing. A write that starts a side effect checks `fencing_token` in the same
  transaction.
- Work leases (reviews sync, AI summaries, sheet rules) carry a holder and an
  expiry and are never cleared at startup. ISU and My ITMO credential rotation
  lock their `service_credentials` row.

On a single host the lease is always held by the only process; it costs one
`UPDATE` every 10 s.

## Mesh

- AmneziaWG, full mesh: a direct tunnel between every pair of nodes, no central
  node. Addresses `10.77.0.1` (home), `10.77.0.2` (YC), `10.77.0.3` (Finland).
- Home opens its tunnels to the VPS nodes with `PersistentKeepalive`, so a new
  home IP or the router NAT does not break the mesh.
- Over the mesh: Caddy to Backend `:8080`, PostgreSQL replication, etcd, the
  Patroni REST API. None of these ports is reachable from outside; the firewall
  allows them only on `awg0`.

## Entry and routing

- DNS slots `n1` to `n5` (`n1.widgets.alllexey.dev` and so on) name a role, not
  a machine. `n4` and `n5` are not in DNS yet. The wildcard `*.alllexey.dev`
  does not cover this level, so an unused slot does not resolve.
- `widgets.alllexey.dev` points home by default. Web `/app` and old clients use
  only this name (the `iw_client` cookie is bound to the host); while home is
  down they need the A record moved to a VPS by hand (TTL 5 min).
- SNI router on the VPS nodes: `nginx` `stream` with `ssl_preread`. Widgets
  names go to Caddy with the PROXY protocol, every other name goes to Xray. It
  never decrypts. At home Caddy owns 443 alone.
- Caddy on every node terminates TLS and proxies to the Backend of every node
  by its mesh address. It checks each `/api/health` every 2 s and sends traffic
  to the one that answers 200; `lb_try_duration 10s` makes a request wait for
  the new active instance during a switch instead of getting 502.
- Rule: Caddy upstreams are only Backend processes at `10.77.0.x:8080`, never a
  public name or another node's 443. Otherwise every entry would look healthy
  and requests could loop between entries.
- Certificates: on-demand TLS in Caddy for `widgets.alllexey.dev` and `n1` to
  `n5`, with an `ask` check that allows only those names. A node gets a
  certificate on the first TLS connection for a name that points to it, so
  moving a DNS record needs no certificate work and no key leaves a node. On
  the VPS nodes port 80 is not free, so the challenge is TLS-ALPN-01 through
  the SNI router; the home edge keeps HTTP-01.

## Clients

- The mobile apps know the slots `n1` to `n5` and probe `/api/health` through
  each. The probe crosses the whole path: entry, mesh, active instance. The app
  stays on the fastest slot and switches only with hysteresis: several failures
  in a row, or a clear gain that lasts. Unresolvable slots are skipped.
- The web app stays on `widgets.alllexey.dev`.

## Scenarios

The home uplink drops for seconds: nothing happens. etcd keeps its quorum, the
leader key outlives the drop, clients with hysteresis stay where they are.

Home dies while it is primary:

| Time | What happens |
|---|---|
| 0 s | home is gone |
| about 20 s | if the home Backend is alive but cannot reach its database, it stops its jobs |
| about 60 s | Patroni at home failed to renew the leader key; home PostgreSQL goes read-only |
| 60-70 s | YC and Finland (2 of 3 votes) promote the replica with the highest priority within the lag limit |
| a few seconds later | that node's Backend sees a primary, takes the expired lease with the next token, starts jobs; its health answers 200 |
| about 2 s later | Caddy on the live nodes sends traffic there; waiting requests go through |
| then | clients that used `n1` move to `n2` or `n3` |

A replica dies: Caddy and clients stop using it; nothing else changes.

Home comes back: Patroni adds it as a replica (`pg_rewind` if its history
diverged). A timer script on every node runs `patronictl switchover --candidate
home` once all of these hold:

- home has been in the cluster without a single drop for 5 hours (any drop
  restarts the count);
- the home replica does not lag;
- it is not a sport sign-up window.

The script does nothing if a switchover is running or home is already primary.
The old instance releases the lease on SIGTERM; the pause is a few seconds.

Replacing a node: bring up the new machine from the shared configuration, add
it to the mesh and to the Patroni and etcd cluster, put its mesh address into
the Caddy upstreams of every node, move the slot's A record, retire the old
node. No app release.

Adding a node: the same with a free slot. If the voters would become even, the
new node does not vote.

## Operations

### Console and access

- The admin console (`home.alllexey.dev`) runs only on the home server. Every
  node has the same `platform` CLI and the same `/srv/platform` layout from
  `srvscripts`; the console runs `platform` commands on the other nodes over
  SSH through the mesh and shows a node selector. Status, logs, doctor and
  config edits work for every node from one place.
- A cluster page in the console: Patroni members and roles (`patronictl
  list`), replication lag, etcd members, the lease holder and its token (the
  `job_leader` row), `/api/health` and `/api/ready` of every Backend, which slot
  points where.
- When home is down the console is down too; every node stays reachable from
  the laptop with plain SSH (`ssh n2`, `ssh n3`) and the same `platform status`,
  `platform logs`, `platform doctor`.
- Logs stay on each node (container logs, Caddy access logs); the console reads
  them on demand. No central log store for now.

### Alerts

- Each node pings its own healthchecks.io check, so a dead node alerts even
  when the console cannot see it.
- The active Backend pings a separate "leader" check every minute: no ping
  means no instance holds the lease.
- A change of primary or of lease holder is logged and sent to the owner.

### Deploy

Today `release.yml` deploys over SSH to the home server (`platform deploy`,
then the smoke URL). With several nodes the same action loops over the nodes:

1. Standby nodes first. `platform deploy` pulls the image, recreates the
   container and waits for `GET /api/ready`: 200 when the process is up and its
   local database answers, whatever its role. (`/api/health` is not usable
   here: a standby answers 503 by design.)
2. The active node last. The old container gets SIGTERM, stops its jobs and
   releases the lease; the new one takes it within seconds; Caddy's
   `lb_try_duration` holds requests over the pause. No database failover is
   involved.
3. Smoke checks through every slot.

- Migrations run only in the instance that holds the lease, on the primary;
  replicas get the schema through WAL. Migrations stay expand-only, so the old
  version runs on the new schema and a standby with the new version never
  touches the schema.
- A node that is down during a deploy is skipped; the deploy succeeds when the
  active node is updated. When the node comes back, a timer takes the image tag
  from the node that runs the active instance and deploys it.
- CI reaches each node directly with its own deploy key restricted to
  `platform deploy` and `platform rollback`, so a dead home server does not
  block a release.
- Rollback is `platform rollback` on every node in the same order.
- Development (`itmowidgets-dev`) stays a single host at home; its pipeline
  does not change.

## Limits

- One dead node is survived, two are not: without quorum the cluster goes
  read-only (with `failsafe_mode` the primary stays only while it reaches every
  node).
- The sheet analyzer and its Claude login exist only at home; on other nodes
  that module reports itself unavailable. The Firebase key and
  `CONNECTIONS_IDENTITY_KEY` are on every node, the identity key the same
  everywhere.
- Pushes stay at most once; an outbox is a later change.
- Rate-limit windows and in-memory caches reset on a switch.

## Single host

The default deployment is one host with one PostgreSQL, used for development at
home and by anyone who runs Backend themselves:

- one `compose.yaml` with Backend and PostgreSQL, started with `docker compose
  up`;
- only the database variables are required; every other setting has a
  working default, and a commented `.env.example` lists them by feature;
- a feature whose keys are missing (Firebase, Gemini, the sheet analyzer, the
  identity key) is off and says so in the startup log, instead of failing the
  start;
- nothing in the code needs Patroni, etcd, the mesh or the slots: on one host
  the database is always primary and the only process always holds the lease.

## What the Go port builds in

Tonight, as part of the port:

- Backend uses only the local database (one DSN);
- warm standby: active only while the local database is primary and the lease
  is held;
- the leader lease with fencing token, self-demotion and release on SIGTERM;
  the lease checked before actions in the world;
- work leases with holders and expiry, row locks for credential rotation;
- `GET /api/health` aware of the lease, `GET /api/ready` for deploys,
  `NODE_NAME`, `X-Node`, `TRUSTED_PROXIES`;
- migrations run only under the lease;
- modules that survive a missing host-local dependency;
- the single-host deployment above.

After the production cut-over, each as its own change: the mesh, Patroni and
etcd, the SNI router and Caddy on the VPS nodes, the DNS slots, slot selection
in the apps, the switch-back script, the console's node selector and cluster
page, the multi-node deploy loop and its catch-up timer.
