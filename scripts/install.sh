#!/usr/bin/env bash
set -euo pipefail

REPOSITORY="$(printenv IWEBIT_ZTNA_GITHUB_REPOSITORY || true)"
if [[ -z "$REPOSITORY" ]]; then
  REPOSITORY="RDFonseca82/iWebIT_ZTNA"
fi
VERSION="$(printenv IWEBIT_ZTNA_VERSION || true)"
if [[ -z "$VERSION" ]]; then
  VERSION="latest"
fi
CONTROL_PLANE_URL="https://agent.iwebit.app/"
ENROLLMENT_TOKEN="$(printenv IWEBIT_ZTNA_ENROLLMENT_TOKEN || true)"
ID_SYNC="$(printenv IWEBIT_ZTNA_ID_SYNC || true)"

if [[ "$EUID" -ne 0 ]]; then
  echo "Run this installer as root." >&2
  exit 1
fi
if [[ -z "$ENROLLMENT_TOKEN" || -z "$ID_SYNC" ]]; then
  echo "Set IWEBIT_ZTNA_ENROLLMENT_TOKEN and IWEBIT_ZTNA_ID_SYNC from the iWebIT Portal." >&2
  exit 1
fi
if ! command -v curl >/dev/null 2>&1 || ! command -v sha256sum >/dev/null 2>&1; then
  echo "curl and sha256sum are required." >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [[ "$VERSION" == "latest" ]]; then
  VERSION="$(curl --fail --silent --show-error \
    -H 'Accept: application/vnd.github+json' \
    "https://api.github.com/repos/$REPOSITORY/releases/latest" |
    sed -n 's/.*"tag_name": "\([^"]*\)".*/\1/p' | head -n 1)"
fi
if [[ -z "$VERSION" ]]; then
  echo "No GitHub release was found." >&2
  exit 1
fi

BASE_URL="https://github.com/$REPOSITORY/releases/download/$VERSION"
ASSET="iwebit-ztna_linux_"$ARCH".tar.gz"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

curl --fail --silent --show-error -L "$BASE_URL/$ASSET" -o "$TMP_DIR/$ASSET"
curl --fail --silent --show-error -L "$BASE_URL/checksums.txt" -o "$TMP_DIR/checksums.txt"
(
  cd "$TMP_DIR"
  CHECKSUM_LINE="$(grep -E " (dist/)?${ASSET}$" checksums.txt | head -n 1 || true)"
  if [[ -z "$CHECKSUM_LINE" ]]; then
    echo "No checksum entry found for $ASSET." >&2
    exit 1
  fi
  printf '%s\n' "$CHECKSUM_LINE" | sed 's#  dist/#  #' | sha256sum -c -
)

SERVICE_USER="iwebit-ztna"
if ! getent group "$SERVICE_USER" >/dev/null 2>&1; then
  groupadd --system "$SERVICE_USER"
fi
if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
  useradd --system --gid "$SERVICE_USER" --home-dir /var/lib/iwebit-ztna --shell /usr/sbin/nologin "$SERVICE_USER"
fi
install -d -o root -g "$SERVICE_USER" -m 0750 /etc/iwebit-ztna
install -d -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0750 /var/lib/iwebit-ztna
chown -R "$SERVICE_USER:$SERVICE_USER" /var/lib/iwebit-ztna
tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR"
install -o root -g root -m 0755 "$TMP_DIR/iwebit-ztna" /usr/bin/iwebit-ztna

cat > /etc/systemd/system/iwebit-ztna.service <<'UNIT'
[Unit]
Description=iWebIT ZTNA Linux Connector
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/bin/iwebit-ztna
Restart=always
RestartSec=10
User=iwebit-ztna
Group=iwebit-ztna
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
CapabilityBoundingSet=
AmbientCapabilities=
ReadWritePaths=/var/lib/iwebit-ztna
EnvironmentFile=-/etc/iwebit-ztna/agent.env

[Install]
WantedBy=multi-user.target
UNIT

printf 'IWEBIT_ZTNA_CONTROL_PLANE_URL=%s\nIWEBIT_ZTNA_ID_SYNC=%s\nIWEBIT_ZTNA_ENROLLMENT_TOKEN=%s\n' \
  "$CONTROL_PLANE_URL" "$ID_SYNC" "$ENROLLMENT_TOKEN" > /etc/iwebit-ztna/agent.env
chown root:"$SERVICE_USER" /etc/iwebit-ztna/agent.env
chmod 0640 /etc/iwebit-ztna/agent.env

systemctl daemon-reload
curl --fail --silent --show-error -L \
  "https://raw.githubusercontent.com/${REPOSITORY}/main/deploy/gateway/iwebit-ztna-update.service" \
  -o /etc/systemd/system/iwebit-ztna-update.service
curl --fail --silent --show-error -L \
  "https://raw.githubusercontent.com/${REPOSITORY}/main/deploy/gateway/iwebit-ztna-update.timer" \
  -o /etc/systemd/system/iwebit-ztna-update.timer
chmod 0644 /etc/systemd/system/iwebit-ztna-update.service /etc/systemd/system/iwebit-ztna-update.timer
systemctl daemon-reload
systemctl enable --now iwebit-ztna iwebit-ztna-update.timer

for _ in $(seq 1 30); do
  if [[ -s /var/lib/iwebit-ztna/credentials.json ]]; then
    sed -i '/^IWEBIT_ZTNA_ENROLLMENT_TOKEN=/d' /etc/iwebit-ztna/agent.env
    systemctl restart iwebit-ztna
    echo "iWebIT ZTNA connector enrolled successfully."
    exit 0
  fi
  sleep 2
done

echo "The connector did not complete enrollment. Check: journalctl -u iwebit-ztna" >&2
exit 1
