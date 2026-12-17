# Baseline latencies

Measured on 2026-12-09 on the Kotlin backend (production, one host at home), as
the reference for the Go port and for the [multi-node scheme](multi-node.md).
Re-run the same scripts after each step and compare.

| Script | What it measures |
|---|---|
| [caddy-latency.sh](caddy-latency.sh) | per-route counts and server-side latency of real traffic, from the Caddy access logs |
| [probe.sh](probe.sh) | latency of the main read routes as a client sees it, from wherever it runs |

## Server side, real traffic

`sh caddy-latency.sh 8`: 208,329 API requests from 2026-12-03 00:24 to
2026-12-09 21:12 MSK (the period includes the uplink outage of 2026-12-08). 17%
are writes (`POST`, `PUT`, `DELETE`). Peak load: 640 requests in one minute, 75
in one second (app starts arrive in bursts). No 5xx on any route.

Milliseconds, measured by Caddy (Backend time plus sending the response):

| Route | Count | p50 | p95 | p99 | Max |
|---|---|---|---|---|---|
| `GET /api/sport/free-sign/entry/my` | 35201 | 3.4 | 17.8 | 29.1 | 1807.8 |
| `GET /api/sport/auto-sign/entry/my` | 35120 | 3.2 | 17.8 | 28.3 | 1811.9 |
| `POST /api/schedule/lessons/sync` | 18197 | 11.2 | 218.5 | 936.2 | 60010.9 |
| `GET /api/sport/sections/slots` | 15142 | 2.4 | 5.6 | 15.1 | 281.5 |
| `GET /api/friends/requests/incoming` | 10460 | 2.7 | 19.9 | 30.4 | 321.9 |
| `GET /api/users/me/data` | 10444 | 2.3 | 19.4 | 29.7 | 322.1 |
| `GET /api/friends/requests/outgoing` | 10348 | 2.7 | 20.2 | 30.4 | 330.6 |
| `GET /api/friends` | 10347 | 5.1 | 23.2 | 34.7 | 335.4 |
| `GET /api/users/me/devices` | 8163 | 2.8 | 21.7 | 31.7 | 320.4 |
| `GET /api/sport/friends/sport-bookings` | 7457 | 7.1 | 28.1 | 51.5 | 321.9 |
| `GET /api/users/me/moderation-notices` | 7111 | 2.1 | 22.1 | 32.0 | 456.1 |
| `PUT /api/users/me/id-token` | 6374 | 13.1 | 63.9 | 215.4 | 16962.8 |
| `POST /api/device/register-device` | 3718 | 6.5 | 13.7 | 42.0 | 2774.5 |
| `GET /api/app/version-info` | 3209 | 2.3 | 24.3 | 33.3 | 322.2 |
| `GET /api/client/events` | 3085 | 30006.4 | 30011.4 | 30013.5 | 30255.3 |
| `POST /api/sport/sign/sync` | 2883 | 8.4 | 34.6 | 108.5 | 1813.0 |
| `GET /api/sport/auto-sign/limits` | 2073 | 2.7 | 6.3 | 22.2 | 307.5 |
| `GET /api/sport/free-sign/queue/current` | 1773 | 2.3 | 6.8 | 22.1 | 227.8 |
| `GET /api/teachers/summary-levels` | 1766 | 2.4 | 5.2 | 10.2 | 38.5 |
| `POST /api/sport/auto-sign/queue/current` | 1765 | 2.4 | 6.0 | 22.0 | 227.8 |
| `GET /api/subjects/{id}/links` | 1701 | 5.9 | 13.1 | 1073.2 | 1582.0 |
| `GET /api/sport/sections/my` | 1465 | 2.0 | 8.2 | 23.6 | 307.5 |

- Plain reads take 2-7 ms; their p95 of about 20 ms comes from the bursts at
  app start, when one client sends a dozen requests at once.
- The two slow routes do not call anything outside:
  - `POST /api/schedule/lessons/sync` (p99 0.9 s, max 60 s) replaces the
    caller's lessons for a period with what the client sent. Its tail follows
    the body size: requests under 50 ms carry 9.7 KB on average, those over
    50 ms 30-35 KB. Caddy's `duration` includes reading the body from a phone,
    and a bigger body is also more rows to write.
  - `PUT /api/users/me/id-token` verifies the JWT locally (JWKS cached) and
    updates the profile and groups. Its body is always about 1.9 KB, so its
    tail (p99 215 ms, 332 requests over 50 ms in 7 days) is server-side: worth
    a look at locks on the user row, since the app sends it together with other
    requests at start.
- `GET /api/client/events` is a 30 s long poll, not a slow route. Through
  several entries it holds one connection per waiting client on the entry and
  on the mesh.

## Between the future nodes

Round trip, milliseconds. Yandex Cloud does not answer ICMP, so for it the time
is a TCP connect to port 443 (one round trip).

| Path | Method | Typical | Spikes |
|---|---|---|---|
| home - Finland | ICMP | 6-7 | up to 194 in one run of 20, 29 in another |
| Finland - home | ICMP | 6.1-6.8 | none in 30 |
| home - YC | TCP connect | 12-15 | up to 64 |
| Finland - YC | TCP connect | 15-16 | none |
| YC - Finland | ICMP | 16.1-16.4 | none |

The spikes come from the home side (the server is on Wi-Fi, see below): the
VPS-to-VPS paths are flat.

## Client side, anonymous

`probe.sh` without a token, 5 rounds: anonymous calls get 401 from the
security filter, so `srv` (first byte minus TLS) is one round trip plus almost
no server work. Median, milliseconds:

| From | TCP connect | TLS done | First byte | srv p50 | srv p95 |
|---|---|---|---|---|---|
| home server (through the router) | 5 | 13 | 17 | 3-4 | 5-12 |
| Finland VPS | 21-25 | 47-51 | 57-150 | 10 | 15-100 |
| YC VPS | 17-20 | 47-67 | 63-157 | 14-108 | 47-153 |
| laptop, its network at the time | 26-91 | 56-198 | 107-289 | 39-125 | 51-212 |

- The home server is connected to the router over Wi-Fi (`wlp3s0`). A ping
  from the server to the router: 0.6 ms at best, 2.5 ms on average, up to
  40 ms (100 pings, mdev 5.7 ms); a cable gives a flat ~0.3 ms. ICMP to the
  public IP is answered by the router itself (6 ms from Finland), while a TCP
  connect to 443 also crosses the Wi-Fi hop and the port forwarding (21-25 ms);
  the Wi-Fi average explains only part of that gap. From the VPS nodes `srv`
  jumps to 50-150 ms in some rounds, while VPS-to-VPS paths are flat. An
  Ethernet cable to the router is the cheapest latency gain for every user and
  a precondition for replication and the mesh at home. An Ethernet cable to the
  router is the cheapest latency gain for every user and a precondition for
  replication and the mesh at home.

## Client side, with a token

`probe.sh` with an ITMO.ID access token of a separate session, 10 rounds,
2026-12-09 22:01-22:02 MSK; every route answered 200. Every request opens a new
connection, so `total` is the worst case (TCP, TLS 1.3, request); an app reuses
its HTTP/2 connection and pays about `srv`. Milliseconds, `srv` p50 / p95:

| Route | Home server | Finland | YC | Laptop |
|---|---|---|---|---|
| `GET /api/app/version-info` | 4.0 / 8.5 | 11.7 / 132.8 | 16.3 / 139.8 | 54.2 / 107.5 |
| `GET /api/sport/free-sign/entry/my` | 4.3 / 10.8 | 11.6 / 128.2 | 16.7 / 126.1 | 42.0 / 149.3 |
| `GET /api/sport/auto-sign/entry/my` | 4.6 / 13.1 | 14.7 / 113.9 | 20.9 / 138.4 | 45.6 / 139.1 |
| `GET /api/users/me/data` | 4.2 / 6.3 | 12.2 / 83.8 | 17.4 / 144.6 | 91.9 / 180.4 |
| `GET /api/friends` | 14.1 / 21.5 | 22.9 / 88.0 | 32.8 / 113.3 | 43.7 / 115.5 |
| `GET /api/friends/requests/incoming` | 4.4 / 15.0 | 11.5 / 17.5 | 17.0 / 130.4 | 53.7 / 95.1 |
| `GET /api/friends/requests/outgoing` | 5.3 / 16.3 | 39.4 / 128.0 | 17.5 / 153.9 | 67.4 / 122.8 |
| `GET /api/users/me/devices` | 4.8 / 10.8 | 19.3 / 94.1 | 16.5 / 49.4 | 52.9 / 119.1 |
| `GET /api/users/me/moderation-notices` | 3.5 / 6.6 | 10.6 / 86.1 | 14.3 / 143.2 | 38.4 / 173.4 |
| `GET /api/sport/friends/sport-bookings` | 26.3 / 115.9 | 43.6 / 140.4 | 40.7 / 142.0 | 76.5 / 187.8 |
| `GET /api/sport/auto-sign/limits` | 4.0 / 7.6 | 16.0 / 46.5 | 17.4 / 65.5 | 69.9 / 127.3 |
| `GET /api/sport/sections/my` | 4.2 / 8.6 | 19.1 / 102.7 | 16.7 / 98.0 | 50.5 / 128.1 |

Full request on a new connection, median: 15-18 ms from the home server, 58-97
ms from Finland, 60-86 ms from YC, 145-258 ms from the laptop.

- Backend itself answers in 3.5-5 ms; `GET /api/friends` (14 ms) and
  `GET /api/sport/friends/sport-bookings` (26 ms, p95 116 ms) are the heavy
  reads.
- From the VPS nodes the median is one round trip plus Backend, as expected;
  the p95 of 80-150 ms on almost every route is the home side again.

### Running it

Authenticated reads, run from every network that matters (home Wi-Fi, mobile,
the VPN through Finland):

```sh
IW_TOKEN=... sh probe.sh home-wifi 10
IW_COOKIE=... sh probe.sh vpn-finland 10
```

`IW_TOKEN` is an ITMO.ID access token (the app's bearer); `IW_COOKIE` is the
value of the web `iw_client` cookie. Only GET routes are called. Write routes
are measured on development (`BASE=https://dev.widgets.alllexey.dev`), never on
production.

## What it means for multi-node

- Backend time is a few milliseconds per request; the network dominates
  everything a client sees.
- A client entering through Finland while home is active pays one extra mesh
  round trip of about 7 ms per request; through YC about 13 ms. Asynchronous
  replication adds nothing to writes.
- The weak part is the home side (Wi-Fi to the router, then the uplink): its
  jitter is larger than the whole cost of the mesh. Clients must switch slots
  with hysteresis, or they will chase the jitter.
