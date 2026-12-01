#!/usr/bin/env bash
# One-time local development database setup (needs sudo for the postgres user).
#
# Creates a login role matching your OS user (peer auth over the local
# socket, no password), the databases "tbs" and "tbs_test" owned by it, and
# the timescaledb extension in each (creating it needs a superuser).
#
# Afterwards:
#   DATABASE_URL='postgres:///tbs?host=/var/run/postgresql'
#   TBS_TEST_DATABASE_URL='postgres:///tbs_test?host=/var/run/postgresql'
set -euo pipefail

# Under "sudo make db-setup", $USER is root: use the invoking user instead.
DBUSER="${DBUSER:-${SUDO_USER:-$USER}}"

sudo -u postgres psql -v ON_ERROR_STOP=1 -q <<SQL
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '${DBUSER}') THEN
    CREATE ROLE "${DBUSER}" LOGIN;
  END IF;
END \$\$;
SQL

for db in tbs tbs_test; do
  if ! sudo -u postgres psql -Atqc "SELECT 1 FROM pg_database WHERE datname = '${db}'" | grep -q 1; then
    sudo -u postgres createdb -O "${DBUSER}" "${db}"
  else
    sudo -u postgres psql -v ON_ERROR_STOP=1 -q -c "ALTER DATABASE \"${db}\" OWNER TO \"${DBUSER}\""
  fi
  sudo -u postgres psql -v ON_ERROR_STOP=1 -q -d "${db}" -c "CREATE EXTENSION IF NOT EXISTS timescaledb"
  echo "database ${db}: ready (owner ${DBUSER}, timescaledb installed)"
done
