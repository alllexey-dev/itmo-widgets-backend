#!/bin/sh
set -eu

# The single-host stack (deploy/go/compose.yaml) gives the superuser the application password, so the superuser must not
# log in over the network: the first line of pg_hba.conf rejects it on every TCP connection. Inside the container it
# still logs in over the local socket. Runs once, on a new data directory, after 001-app-role.sh.
hba="$PGDATA/pg_hba.conf"
rules=$(cat "$hba")
printf 'host all %s all reject\n%s\n' "$POSTGRES_USER" "$rules" > "$hba"
