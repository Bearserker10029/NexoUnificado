#!/bin/sh
# Alta de la cuenta del proveedor que usa /voip-sso/proveedor/.
#
#   docker exec -i -e ADMIN_USER=proveedor -e ADMIN_EMAIL=proveedor@nexo.test \
#     -e ADMIN_PASSWORD='Temporal#2026' nexo-keycloak sh -s < scripts/crear-admin-proveedor.sh
#
# Crea la cuenta en el realm "nexo" con clave temporal y segundo factor, y la
# agrega a nexo-administradores. Es idempotente.
set -eu
: "${ADMIN_USER:?}" "${ADMIN_EMAIL:?}" "${ADMIN_PASSWORD:?}"
realm=nexo
group=nexo-administradores
config=$(mktemp)
trap 'rm -f "$config"' EXIT
kcadm() { /opt/keycloak/bin/kcadm.sh "$@" --config "$config"; }
kcadm config credentials --server http://localhost:8080 --realm master \
  --user "$KC_BOOTSTRAP_ADMIN_USERNAME" --password "$KC_BOOTSTRAP_ADMIN_PASSWORD"

find_group() {
  kcadm get groups -r "$realm" -q search="$group" -q exact=true --fields id,name --format csv --noquotes |
    sed -n "s/^\([^,]*\),$group\$/\1/p;s/^$group,\(.*\)\$/\1/p" | head -1
}
gid=$(find_group)
if [ -z "$gid" ]; then
  kcadm create groups -r "$realm" -s name="$group"
  gid=$(find_group)
fi

uid=$(kcadm get users -r "$realm" -q username="$ADMIN_USER" -q exact=true --fields id --format csv --noquotes)
if [ -z "$uid" ]; then
  kcadm create users -r "$realm" -s username="$ADMIN_USER" -s enabled=true -s emailVerified=true \
    -s email="$ADMIN_EMAIL" -s firstName="Proveedor" -s lastName="Nexo" \
    -s 'requiredActions=["CONFIGURE_TOTP"]'
  uid=$(kcadm get users -r "$realm" -q username="$ADMIN_USER" -q exact=true --fields id --format csv --noquotes)
  kcadm set-password -r "$realm" --username "$ADMIN_USER" --new-password "$ADMIN_PASSWORD" --temporary
fi
kcadm update "users/$uid/groups/$gid" -r "$realm" -s realm="$realm" -s userId="$uid" -s groupId="$gid" -n
echo "Cuenta del proveedor $ADMIN_USER lista. Panel: /voip-sso/proveedor/"
