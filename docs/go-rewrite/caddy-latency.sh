#!/bin/sh
# Per-route request counts and server-side latency of production, from the
# Caddy access logs on the home server. Run from a machine with `ssh
# alllexey.dev`:
#
#   sh caddy-latency.sh [days] [host]
#
# Only method, path template, duration and status leave the server: headers
# (tokens, cookies) and query strings are dropped there. `duration` is measured
# by Caddy from the request to the end of the response, so it includes Backend
# and the time to send the body, but not the client's network before the
# request.
set -eu

days=${1:-7}
host=${2:-widgets.alllexey.dev}

ssh alllexey.dev sh -s "$days" "$host" <<'REMOTE' | sort -t"$(printf '\t')" -k1,1 -k2,2n | awk -F'\t' '
function flush() { if (n > 0) {
  i50 = int(n * 0.50) + 1; i95 = int(n * 0.95) + 1; i99 = int(n * 0.99) + 1
  if (i95 > n) i95 = n; if (i99 > n) i99 = n
  printf "%7d %8.1f %8.1f %8.1f %9.1f %5.1f%%  %s\n", n, v[i50], v[i95], v[i99], v[n], e * 100 / n, k } }
{ if ($1 != k) { flush(); k = $1; n = 0; e = 0 } v[++n] = $2; if ($3 >= 500) e++ }
END { flush() }' | sort -k1,1nr | { printf '%7s %8s %8s %8s %9s %6s  %s\n' count p50 p95 p99 max 5xx 'route (ms)'; cat; }
days=$1
host=$2
docker exec caddy sh -c "
  cd /data/access-logs
  files=\$(ls -t access-*.log.gz | head -n $days)
  { zcat \$files; cat access.log; }
" | grep -F "\"host\":\"$host\"" | grep -F '"uri":"/api/' | awk '
{
  m = $0; sub(/.*"method":"/, "", m); sub(/".*/, "", m)
  u = $0; sub(/.*"uri":"/, "", u); sub(/".*/, "", u); sub(/\?.*/, "", u)
  d = $0; sub(/.*"duration":/, "", d); sub(/,.*/, "", d)
  s = $0; sub(/.*"status":/, "", s); sub(/,.*/, "", s)
  n = split(u, p, "/"); out = ""
  for (i = 2; i <= n; i++) { seg = p[i]
    if (seg ~ /^[0-9]+$/ || seg ~ /^[0-9a-fA-F-]{16,}$/ || seg ~ /^[A-Za-z0-9_-]{24,}$/) seg = "{id}"
    out = out "/" seg }
  printf "%s %s\t%.1f\t%s\n", m, out, d * 1000, s
}'
REMOTE
