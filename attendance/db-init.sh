#!/bin/sh
# Crea la base y el usuario de asistencia en la MariaDB compartida. Es
# idempotente: se puede ejecutar en cada arranque sin borrar datos.
set -eu
: "${MARIADB_ROOT_PASSWORD:?}" "${ATTENDANCE_DB_PASSWORD:?}"

escaped=$(printf '%s' "$ATTENDANCE_DB_PASSWORD" | sed "s/'/''/g")

i=0
until mariadb --protocol=tcp -h nextcloud-db -u root -p"$MARIADB_ROOT_PASSWORD" \
  -e 'SELECT 1' >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 60 ]; then
    echo "ERROR: MariaDB no respondio a tiempo." >&2
    exit 1
  fi
  sleep 2
done

mariadb --protocol=tcp -h nextcloud-db -u root -p"$MARIADB_ROOT_PASSWORD" <<SQL
CREATE DATABASE IF NOT EXISTS nexo_attendance
  CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'nexo_attendance'@'%' IDENTIFIED BY '${escaped}';
ALTER USER 'nexo_attendance'@'%' IDENTIFIED BY '${escaped}';
GRANT ALL PRIVILEGES ON nexo_attendance.* TO 'nexo_attendance'@'%';
FLUSH PRIVILEGES;
SQL

echo "Base nexo_attendance y usuario nexo_attendance listos."
