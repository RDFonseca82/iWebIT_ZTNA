#!/usr/bin/env bash
set -euo pipefail

REPOSITORY="${IWEBIT_ZTNA_GITHUB_REPOSITORY:-RDFonseca82/iWebIT_ZTNA}"
VERSION="${IWEBIT_ZTNA_VERSION:-latest}"
CONTROL_PLANE_URL="${IWEBIT_ZTNA_CONTROL_PLANE_URL:-https://agent.iwebit.app}"
RELAY_NAME="${IWEBIT_ZTNA_RELAY_NAME:-ztna.iwebit.app}"
RELAY_LISTEN="${IWEBIT_ZTNA_RELAY_LISTEN:-127.0.0.1:9100}"
RELAY_AUTO_UPDATE="${IWEBIT_ZTNA_RELAY_AUTO_UPDATE:-true}"
RELAY_SIGNING_KEY="${IWEBIT_ZTNA_RELAY_SIGNING_KEY:-}"
RELAY_API_KEY="${IWEBIT_ZTNA_RELAY_API_KEY:-}"
ASSET="iwebit-ztna_relay_linux_amd64"
BASE_URL="https://github.com/${REPOSITORY}/releases/download/${VERSION}"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

if [[ "$EUID" -ne 0 ]]; then
  echo "Execute este instalador com sudo bash." >&2
  exit 1
fi
if [[ -z "$RELAY_SIGNING_KEY" || ${#RELAY_SIGNING_KEY} -lt 32 ]]; then
  echo "IWEBIT_ZTNA_RELAY_SIGNING_KEY tem de ter pelo menos 32 caracteres e ser a mesma chave configurada no Portal." >&2
  exit 1
fi
if [[ -z "$RELAY_API_KEY" || ${#RELAY_API_KEY} -lt 32 ]]; then
  echo "IWEBIT_ZTNA_RELAY_API_KEY tem de ter pelo menos 32 caracteres e ser a mesma chave configurada no Portal." >&2
  exit 1
fi
if [[ "$VERSION" == "latest" ]]; then
  VERSION="$(curl --fail --silent --show-error -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/$REPOSITORY/releases/latest" | sed -n 's/.*"tag_name": "\([^"]*\)".*/\1/p' | head -n 1)"
  [[ -n "$VERSION" ]] || { echo "Não foi encontrada uma release ZTNA." >&2; exit 1; }
  BASE_URL="https://github.com/${REPOSITORY}/releases/download/${VERSION}"
fi

curl --fail --silent --show-error -L "$BASE_URL/$ASSET" -o "$TMP_DIR/$ASSET"
curl --fail --silent --show-error -L "$BASE_URL/checksums.txt" -o "$TMP_DIR/checksums.txt"
grep -E "^(.*[[:space:]])(dist/)?$ASSET$" "$TMP_DIR/checksums.txt" | sed 's#  dist/#  #' | (cd "$TMP_DIR" && sha256sum -c -)

getent group iwebit-ztna >/dev/null 2>&1 || groupadd --system iwebit-ztna
id iwebit-ztna >/dev/null 2>&1 || useradd --system --gid iwebit-ztna --home-dir /var/lib/iwebit-ztna-relay --shell /usr/sbin/nologin iwebit-ztna
install -d -o root -g root -m 0755 /usr/local/lib/iwebit-ztna
install -d -o iwebit-ztna -g iwebit-ztna -m 0750 /etc/iwebit-ztna-relay /var/lib/iwebit-ztna-relay
install -o root -g root -m 0755 "$TMP_DIR/$ASSET" /usr/local/lib/iwebit-ztna/iwebit-ztna-relay

cat > /etc/iwebit-ztna-relay/relay.env <<EOF
IWEBIT_ZTNA_CONTROL_PLANE_URL=$CONTROL_PLANE_URL
IWEBIT_ZTNA_RELAY_API_KEY=$RELAY_API_KEY
IWEBIT_ZTNA_RELAY_SIGNING_KEY=$RELAY_SIGNING_KEY
IWEBIT_ZTNA_RELAY_NAME=$RELAY_NAME
IWEBIT_ZTNA_RELAY_LISTEN=$RELAY_LISTEN
IWEBIT_ZTNA_RELAY_AUTO_UPDATE=$RELAY_AUTO_UPDATE
IWEBIT_ZTNA_RELAY_DATA_DIR=/var/lib/iwebit-ztna-relay
IWEBIT_ZTNA_GITHUB_REPOSITORY=$REPOSITORY
EOF
chown root:iwebit-ztna /etc/iwebit-ztna-relay/relay.env
chmod 0640 /etc/iwebit-ztna-relay/relay.env

for unit in iwebit-ztna-relay.service iwebit-ztna-relay-update.service iwebit-ztna-relay-update.timer; do
  curl --fail --silent --show-error -L "https://github.com/$REPOSITORY/raw/refs/heads/main/deploy/relay/$unit" -o "/etc/systemd/system/$unit"
done
systemctl daemon-reload
systemctl enable --now iwebit-ztna-relay-update.timer
systemctl enable --now iwebit-ztna-relay.service
systemctl --no-pager --full status iwebit-ztna-relay.service
