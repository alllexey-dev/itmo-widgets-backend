#!/bin/sh
# Measures the latency of the most used read routes as a client sees it.
#
#   IW_TOKEN=<ITMO.ID access token> sh probe.sh [label] [rounds]
#   IW_COOKIE=<iw_client cookie value> sh probe.sh [label] [rounds]
#
# Only GET requests: production data is never changed. The token is passed to
# curl through stdin, so it never shows in the process list or the output.
# BASE overrides the target (default https://widgets.alllexey.dev).
# Columns, in milliseconds: tcp = TCP connect, tls = TLS done, ttfb = first
# byte, total; srv = ttfb - tls (server time plus one round trip).
set -eu

label=${1:-$(hostname -s)}
rounds=${2:-10}
base=${BASE:-https://widgets.alllexey.dev}

routes='
/api/app/version-info
/api/sport/free-sign/entry/my
/api/sport/auto-sign/entry/my
/api/users/me/data
/api/friends
/api/friends/requests/incoming
/api/friends/requests/outgoing
/api/users/me/devices
/api/users/me/moderation-notices
/api/sport/friends/sport-bookings
/api/sport/auto-sign/limits
/api/sport/sections/my
'

auth() {
  if [ -n "${IW_TOKEN:-}" ]; then
    printf 'header = "Authorization: Bearer %s"\n' "$IW_TOKEN"
  elif [ -n "${IW_COOKIE:-}" ]; then
    printf 'cookie = "iw_client=%s"\n' "$IW_COOKIE"
  fi
}

if [ -z "${IW_TOKEN:-}${IW_COOKIE:-}" ]; then
  echo "no IW_TOKEN or IW_COOKIE: only anonymous routes will answer 200" >&2
fi

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

i=0
while [ "$i" -lt "$rounds" ]; do
  for r in $routes; do
    auth | curl -sS -o /dev/null -K - --max-time 20 \
      -H 'Accept: application/json' -H 'X-Client: kind=probe' \
      -w "$r\t%{http_code}\t%{time_connect}\t%{time_appconnect}\t%{time_starttransfer}\t%{time_total}\n" \
      "$base$r" >> "$tmp" || printf '%s\t000\t0\t0\t0\t0\n' "$r" >> "$tmp"
  done
  i=$((i + 1))
done

printf '%s, %s, %s rounds, %s\n\n' "$label" "$base" "$rounds" "$(date '+%F %H:%M %Z')"
printf '%-36s %4s %6s %6s %6s %6s %6s %6s\n' route code tcp tls ttfb total srv srv95
for r in $routes; do
  grep -F "$(printf '%s\t' "$r")" "$tmp" | awk -F'\t' -v r="$r" '
    { code=$2; tcp[NR]=$3*1000; tls[NR]=$4*1000; tt[NR]=$5*1000; tot[NR]=$6*1000; srv[NR]=($5-$4)*1000 }
    END { print r, code, med(tcp), med(tls), med(tt), med(tot), med(srv), p95(srv) }
    function sorted(a, b,  n, i, j, t) { n=0; for (i in a) b[++n]=a[i]
      for (i=2; i<=n; i++) { t=b[i]; for (j=i-1; j>0 && b[j]>t; j--) b[j+1]=b[j]; b[j+1]=t } return n }
    function med(a,  b, n) { n=sorted(a, b); return b[int((n+1)/2)] }
    function p95(a,  b, n, k) { n=sorted(a, b); k=int(n*0.95+0.999); return b[k] }
  ' | awk '{ printf "%-36s %4s %6.1f %6.1f %6.1f %6.1f %6.1f %6.1f\n", $1, $2, $3, $4, $5, $6, $7, $8 }'
done
