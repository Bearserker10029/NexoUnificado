#!/bin/sh
# Alta masiva de cuentas de una institución educativa desde un CSV.
#
#   docker cp cuentas.csv nexo-keycloak:/tmp/cuentas.csv
#   docker exec -i -e TENANT=edu -e INITIAL_PASSWORD='Temporal#2026' \
#     -e CSV_PATH=/tmp/cuentas.csv nexo-keycloak sh -s < scripts/crear-usuarios-edu.sh
#
# CSV con encabezado: usuario,nombre,rol[,correo]
#   rol = docente | alumno | apoderado (apoderado solo en colegios)
# El usuario puede ir con o sin el prefijo de la institución: "ana" pasa a
# "edu.ana". Cada cuenta recibe una clave temporal (INITIAL_PASSWORD) que debe
# cambiar en el primer ingreso, y los grupos del rol y de los servicios
# contratados. Es idempotente: repetir el CSV no duplica cuentas.
# Estas cuentas aparecen en el aula cuando el docente carga el mismo CSV de
# alumnos en una sección (el aula identifica a las personas por su usuario).
set -eu
: "${TENANT:?}" "${INITIAL_PASSWORD:?}" "${CSV_PATH:?}"
[ -r "$CSV_PATH" ] || { echo "No se puede leer $CSV_PATH" >&2; exit 1; }
realm="nexo-$TENANT"
config=$(mktemp)
trap 'rm -f "$config"' EXIT
kcadm() { /opt/keycloak/bin/kcadm.sh "$@" --config "$config"; }
kcadm config credentials --server http://localhost:8080 --realm master \
  --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD"

group_id() {
  kcadm get groups -r "$realm" -q search="$1" -q exact=true --fields id,name --format csv --noquotes |
    sed -n "s/^\([^,]*\),$1\$/\1/p;s/^$1,\(.*\)\$/\1/p" | head -1
}

join_group() { # usuario_id grupo
  gid=$(group_id "$2")
  if [ -n "$gid" ]; then
    kcadm update "users/$1/groups/$gid" -r "$realm" -s realm="$realm" -s userId="$1" -s groupId="$gid" -n || true
  fi
}

created=0
line=0
while IFS=, read -r user name role email _rest; do
  line=$((line + 1))
  [ "$line" -eq 1 ] && continue
  user=$(printf '%s' "$user" | tr -d '\r' | tr 'A-Z' 'a-z' | tr -d ' ')
  name=$(printf '%s' "$name" | tr -d '\r')
  role=$(printf '%s' "$role" | tr -d '\r' | tr 'A-Z' 'a-z' | tr -d ' ')
  email=$(printf '%s' "$email" | tr -d '\r')
  [ -n "$user" ] || continue
  user=${user#"$TENANT".}; user=${user#"$TENANT"_}; user=${user#"$TENANT"-}
  username="$TENANT.$user"
  case "$user" in
    *[!a-z0-9._-]*|"") echo "Línea $line: usuario inválido ($user)" >&2; continue ;;
  esac
  case "$role" in
    docente) group="$TENANT-docentes" ;;
    alumno) group="$TENANT-alumnos" ;;
    apoderado) group="$TENANT-apoderados" ;;
    *) echo "Línea $line: rol inválido ($role); use docente, alumno o apoderado" >&2; continue ;;
  esac
  if [ -z "$(group_id "$group")" ]; then
    echo "Línea $line: el grupo $group no existe en $realm (¿es un colegio? los apoderados solo existen allí)" >&2
    continue
  fi
  uid=$(kcadm get users -r "$realm" -q username="$username" -q exact=true --fields id --format csv --noquotes)
  if [ -z "$uid" ]; then
    first=${name%% *}; last=${name#* }; [ "$last" = "$name" ] && last="-"
    mail=${email:-"$username@$TENANT.invalid"}
    kcadm create users -r "$realm" -s username="$username" -s enabled=true -s emailVerified=true \
      -s email="$mail" -s firstName="$first" -s lastName="$last"
    uid=$(kcadm get users -r "$realm" -q username="$username" -q exact=true --fields id --format csv --noquotes)
    kcadm set-password -r "$realm" --userid "$uid" --new-password "$INITIAL_PASSWORD" --temporary
    created=$((created + 1))
  fi
  join_group "$uid" "$group"
  join_group "$uid" "$TENANT-todos"
  for service in aula capacitacion chat telefonia videoconferencia; do
    join_group "$uid" "$TENANT-servicio-$service"
  done
done < "$CSV_PATH"
echo "Cuentas nuevas en $realm: $created."
