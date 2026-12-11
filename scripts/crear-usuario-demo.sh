#!/bin/sh
# Alta de un usuario normal (sin OTP) en el realm nexo-<TENANT>, para pruebas y demos.
#
#   docker exec -i -e TENANT=acme -e USER_NAME=acme1 -e USER_PASSWORD=%CLAVE% \
#     nexo-keycloak sh -s < scripts\crear-usuario-demo.sh
#
# Idempotente: si el usuario existe, solo repone la clave y los grupos.
set -eu
: "${TENANT:?}" "${USER_NAME:?}" "${USER_PASSWORD:?}"
realm="nexo-$TENANT"
config=$(mktemp)
trap 'rm -f "$config"' EXIT
kcadm() { /opt/keycloak/bin/kcadm.sh "$@" --config "$config"; }
kcadm config credentials --server http://localhost:8080 --realm master \
  --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD" >/dev/null

uid=$(kcadm get users -r "$realm" -q username="$USER_NAME" -q exact=true --fields id --format csv --noquotes)
if [ -z "$uid" ]; then
  kcadm create users -r "$realm" -s username="$USER_NAME" -s enabled=true -s emailVerified=true \
    -s firstName="$USER_NAME" -s lastName="Demo" -s email="$USER_NAME@$TENANT.test"
  uid=$(kcadm get users -r "$realm" -q username="$USER_NAME" -q exact=true --fields id --format csv --noquotes)
fi
kcadm set-password -r "$realm" --userid "$uid" --new-password "$USER_PASSWORD"
for group in "$TENANT-todos" "$TENANT-servicio-chat" "$TENANT-servicio-telefonia" "$TENANT-servicio-videoconferencia" "$TENANT-servicio-capacitacion" "$TENANT-servicio-asistente-ia"; do
  gid=$(kcadm get groups -r "$realm" -q search="$group" -q exact=true --fields id,name --format csv --noquotes |
    sed -n "s/^\([^,]*\),$group\$/\1/p;s/^$group,\(.*\)\$/\1/p" | head -1)
  [ -n "$gid" ] && kcadm update "users/$uid/groups/$gid" -r "$realm" -s realm="$realm" -s userId="$uid" -s groupId="$gid" -n || true
done
echo "Usuario $USER_NAME listo en $realm."
