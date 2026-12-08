#!/bin/sh
# Habilita TOTP en todos los realms nexo, incluidos los que ya existen en el volumen.
# Solo es obligatorio por defecto en el realm del proveedor ("nexo"). En las
# empresas lo exige el alta de administradores y voip-gateway al iniciar sesión.
set -eu
: "${KC_ADMIN_USER:?}" "${KC_ADMIN_PASSWORD:?}"
KC=/opt/keycloak/bin/kcadm.sh

attempt=0
until "$KC" config credentials --server http://keycloak:8080 --realm master \
	--user "$KC_ADMIN_USER" --password "$KC_ADMIN_PASSWORD" >/dev/null 2>&1; do
	attempt=$((attempt + 1))
	if [ "$attempt" -ge 60 ]; then
		echo "Keycloak no estuvo listo para habilitar TOTP." >&2
		exit 1
	fi
	echo "Esperando a Keycloak para configurar TOTP (${attempt}/60)..."
	sleep 5
done

realms=$("$KC" get realms --fields realm --format csv --noquotes | tr -d '\r' | grep '^nexo' || true)
[ -n "$realms" ] || { echo "No se encontraron realms nexo." >&2; exit 1; }

printf '%s\n' "$realms" | while IFS= read -r realm; do
	[ -n "$realm" ] || continue
	"$KC" update "realms/$realm" \
		-s otpPolicyType=totp \
		-s otpPolicyAlgorithm=HmacSHA1 \
		-s otpPolicyDigits=6 \
		-s otpPolicyPeriod=30
	"$KC" update authentication/required-actions/CONFIGURE_TOTP -r "$realm" \
		-s enabled=true -s "defaultAction=$([ "$realm" = nexo ] && echo true || echo false)"
	# El apellido es opcional: sin esto Keycloak pide completar el perfil.
	profile=$("$KC" get users/profile -r "$realm" | tr -d '' |
		sed '/"name" : "lastName"/,/"permissions"/{/"required" : {/,/}/d;}')
	printf '%s' "$profile" | "$KC" update users/profile -r "$realm" -f -
	echo "TOTP configurado en $realm."
done
