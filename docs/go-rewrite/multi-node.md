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
- Backend runs on every node (warm standby). Every 3 s a standby checks
  `pg_is_in_recovery()` on the local database and tries to take the leader
  lease. No Patroni callbacks start or stop it.
- An instance is active only while all three hold: it holds the lease, its
  local database was a primary at its last look, and it has finished the
  migrations in this term of the lease (the term is the fencing token it took
  the lease with). Only the active instance fires Leader jobs; Local jobs run
  in every process. Every instance serves HTTP from the start.
- `GET /api/health` answers 200 only on the active instance and 503 elsewhere;
  the body names the node. Every response carries `X-Node`
  ([Health and readiness](#health-and-readiness)).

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
  anyone else can take the lease at 30 s. A failed renewal is retried after
  2 s; every lease statement has a 5 s deadline. Losing the lease cancels the
  contexts of the running Leader jobs at once.
- A replica never takes the lease, and an instance whose database turns into a
  replica gives it up at once.
- On SIGTERM: stop jobs, then release with `expires_at = now() WHERE holder =
  me AND fencing_token = my_token`, so a planned switch hands over without
  waiting for expiry.
- Jobs check the lease before every action in the world, not only before
  writing: `Held` reads memory (taken or renewed less than 20 s ago) and is
  cheap enough for every push or call. The transaction that records the
  decision to act calls `Fence`: it reads the row `FOR SHARE` and fails unless
  it still names this holder and token and has not expired, so nobody takes
  the lease before that transaction ends. Such transactions stay short: a
  renewal waits for them.
- Work leases (reviews sync, AI summaries, sheet rules) carry a holder and an
  expiry and are never cleared at startup. ISU and My ITMO credential rotation
  runs under a session advisory lock per credential, with no transaction open
  across the upstream call, and stores the new value in a short transaction
  only while the row still holds the value that was used.

On a single host the lease is always held by the only process; it costs one
`UPDATE` every 10 s.

The Go side is `internal/platform/leader` (the lease) and `internal/app` (the
roles, migrations and shutdown below); the row and the work-lease columns are
`V44__job_leader.sql`.

### Health and readiness

Both probes are answered by the outermost middleware
(`internal/platform/health`): before the HTTP counter and authentication, so
they are anonymous and not counted. HEAD is answered like GET; other methods
on these paths go through the normal chain. The bodies are small plain JSON,
not the envelope, with `Content-Type: application/json` and
`Cache-Control: no-store`.

| Probe | 200 | 503 |
|---|---|---|
| `GET /api/health` | `{"status":"active","node":"<NODE_NAME>"}` on the active instance | `{"status":"standby","node":"<NODE_NAME>"}` everywhere else, and from the moment shutdown begins |
| `GET /api/ready` | `{"status":"ready","node":"<NODE_NAME>"}` while the local database answers a ping within 2 s, whatever the role, also during shutdown | `{"status":"unavailable","node":"<NODE_NAME>"}` |

`/api/health` reads memory only and answers at once. Every response, these
and the security chain's 401 and 404 included, carries `X-Node: <NODE_NAME>`.

### Migrations

- The active instance migrates: on taking the lease it runs the migrations,
  and only then reports active, so no Leader job fires on a schema it has not
  checked. This repeats at the start of every term; a migration that fails for
  another reason than validation is retried every 2 s while the lease is held.
- Bootstrap: when `job_leader` does not exist yet (a schema older than `V44`,
  an empty database included), a primary migrates first, under the runner's
  own session advisory lock, and then takes the lease.
- A standby never migrates: the lease loop looks at `pg_is_in_recovery()`
  before it touches the table, so a replica never reaches either path.
- A history that does not match the scripts (a changed checksum or
  description, a failed row, a missing or pending-below-max script) is fatal:
  the instance shuts down in the order below, releases the lease and exits
  non-zero.

### Shutdown

On SIGTERM (or SIGINT) the process shuts down in a fixed order:

1. `/api/health` turns 503 at once and the scheduler's gate holds no Leader
   job.
2. The scheduler stops: running jobs are cancelled and waited for up to 10 s.
3. The lease loop stops (a lease statement in flight ends within its 5 s
   deadline) and the lease is released (one statement, 5 s deadline).
4. The HTTP server drains the requests in flight for up to 20 s, then closes
   what is left.
5. The daily counters are flushed one last time (up to 5 s).
6. The database pool closes.

The bounds add up to about 45 s. The container's stop grace period must be at
least that (Docker's default of 10 s kills the process in the middle of the
drain), or requests in flight are cut and the last minute of counts is lost.
`/api/ready` stays 200 during shutdown while the database answers.

### Configuration

Variables the Go image adds; all have defaults, so a single host needs none of
them.

| Variable | Default | Meaning |
|---|---|---|
| `NODE_NAME` | the host name (`node` if it is not 1-64 characters of `A-Za-z0-9._-`) | the `X-Node` value, the probe bodies and the lease holder `<NODE_NAME>/<random>` |
| `TRUSTED_PROXIES` | `127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fec0::/10` | peers whose `X-Real-IP` is believed (CIDRs or addresses, comma-separated) |
| `DB_MAX_CONNS` | `20` (at least 4) | the pool size; nested `InNewTx` transactions need spare connections |
| `SERVER_PORT` | `8080` | the listener |
| `FEATURE_<NAME>_ENABLED` | on | a module switch ([README](README.md#modules)); `true`/`false` (also `on`/`off`, `yes`/`no`, `1`/`0`) |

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

- Migrations run only in the instance that holds the lease, on the primary
  ([Migrations](#migrations)); replicas get the schema through WAL. Migrations
  stay expand-only, so the old version runs on the new schema and a standby
  with the new version never touches the schema.
- The stop grace period of the Backend container is at least 45 s
  ([Shutdown](#shutdown)).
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
- The sheet analyzer and its Codex login exist only at home; on other nodes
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
- a feature whose keys are missing says so in the startup log instead of
  failing the start, and only the part that needs the key is off: without the
  Firebase key devices still register and pushes are only logged, without the
  identity key identity requests answer 409, without the Gemini setup or the
  sheet analyzer those modules behave as switched off;
- nothing in the code needs Patroni, etcd, the mesh or the slots: on one host
  the database is always primary and the only process always holds the lease.

## What the Go port builds in

As part of the port (wave 0 has the lease, the probes, migrations under the
lease, `NODE_NAME`, `X-Node` and `TRUSTED_PROXIES`; the work leases and the
credential row locks come with their features):

- Backend uses only the local database (one DSN);
- warm standby: active only while the local database is primary and the lease
  is held;
- the leader lease with fencing token, self-demotion and release on SIGTERM;
  the lease checked before actions in the world;
- work leases with holders and expiry, the advisory-lock guard for credential rotation;
- `GET /api/health` aware of the lease, `GET /api/ready` for deploys,
  `NODE_NAME`, `X-Node`, `TRUSTED_PROXIES`;
- migrations run only under the lease;
- modules that survive a missing host-local dependency;
- the single-host deployment above.

After the production cut-over, each as its own change: the mesh, Patroni and
etcd, the SNI router and Caddy on the VPS nodes, the DNS slots, slot selection
in the apps, the switch-back script, the console's node selector and cluster
page, the multi-node deploy loop and its catch-up timer.
