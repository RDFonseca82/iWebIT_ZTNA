#!/usr/bin/env bash
# Installs the dedicated iWebIT ZTNA relay from the latest verified release.
# It deliberately does not open firewall ports or request TLS certificates.
set -Eeuo pipefail

readonly REPOSITORY="${IWEBIT_ZTNA_GITHUB_REPOSITORY:-RDFonseca82/iWebIT_ZTNA}"
readonly REQUESTED_VERSION="${IWEBIT_ZTNA_VERSION:-latest}"
readonly ASSET="iwebit-ztna_relay_linux_amd64"
readonly RAW_URL="https://raw.githubusercontent.com/${REPOSITORY}/main/deploy/relay"
readonly INSTALL_DIR="/usr/local/lib/iwebit-ztna"
readonly CONFIG_DIR="/etc/iwebit-ztna-relay"
readonly DATA_DIR="/var/lib/iwebit-ztna-relay"
readonly SERVICE_USER="iwebit-ztna"

fail() { echo "Erro: $*" >&2; exit 1; }
require() { [[ -n "${!1:-}" ]] || fail "A variável ${1} é obrigatória."; }

[[ ${EUID} -eq 0 ]] || fail "Execute como root: sudo -E bash install.sh"
[[ "$(uname -m)" == "x86_64" ]] || fail "Esta release do relay requer Ubuntu amd64 (x86_64)."
require IWEBIT_ZTNA_RELAY_SIGNING_KEY
require IWEBIT_ZTNA_RELAY_API_KEY
[[ ${#IWEBIT_ZTNA_RELAY_SIGNING_KEY} -ge 32 ]] || fail "IWEBIT_ZTNA_RELAY_SIGNING_KEY deve ter pelo menos 32 caracteres."
[[ ${#IWEBIT_ZTNA_RELAY_API_KEY} -ge 32 ]] || fail "IWEBIT_ZTNA_RELAY_API_KEY deve ter pelo menos 32 caracteres."

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y --no-install-recommends ca-certificates curl

getent group "${SERVICE_USER}" >/dev/null 2>&1 || groupadd --system "${SERVICE_USER}"
id -u "${SERVICE_USER}" >/dev/null 2>&1 || useradd --system --gid "${SERVICE_USER}" --home "${DATA_DIR}" --shell /usr/sbin/nologin "${SERVICE_USER}"
install -d -o root -g root -m 0755 "${INSTALL_DIR}" "${CONFIG_DIR}"
install -d -o "${SERVICE_USER}" -g "${SERVICE_USER}" -m 0750 "${DATA_DIR}"

temporary_dir="$(mktemp -d)"
trap 'rm -rf "${temporary_dir}"' EXIT
release_version="${REQUESTED_VERSION}"
if [[ "${release_version}" == "latest" ]]; then
    release_version="$(curl --fail --silent --show-error -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/${REPOSITORY}/releases/latest" | sed -n 's/.*"tag_name": "\([^"]*\)".*/\1/p' | head -n 1)"
    [[ -n "${release_version}" ]] || fail "Não foi encontrada uma release ZTNA para ${REPOSITORY}."
fi
base_url="https://github.com/${REPOSITORY}/releases/download/${release_version}"

curl --fail --location --silent --show-error "${base_url}/${ASSET}" -o "${temporary_dir}/${ASSET}"
curl --fail --location --silent --show-error "${base_url}/checksums.txt" -o "${temporary_dir}/checksums.txt"
expected="$(awk -v asset="${ASSET}" '$2 ~ ("(^|/)" asset "$") { print $1; exit }' "${temporary_dir}/checksums.txt")"
[[ "${expected}" =~ ^[a-fA-F0-9]{64}$ ]] || fail "Não foi encontrado um SHA-256 válido para ${ASSET}."
actual="$(sha256sum "${temporary_dir}/${ASSET}" | awk '{print $1}')"
[[ "${actual}" == "${expected,,}" ]] || fail "Checksum inválido: o binário não foi instalado."
install -o root -g root -m 0755 "${temporary_dir}/${ASSET}" "${INSTALL_DIR}/iwebit-ztna-relay"

for unit in iwebit-ztna-relay.service iwebit-ztna-relay-update.service iwebit-ztna-relay-update.timer; do
    curl --fail --location --silent --show-error "${RAW_URL}/${unit}" -o "/etc/systemd/system/${unit}"
    chmod 0644 "/etc/systemd/system/${unit}"
done

control_plane_url="${IWEBIT_ZTNA_CONTROL_PLANE_URL:-https://agent.iwebit.app}"
relay_name="${IWEBIT_ZTNA_RELAY_NAME:-ztna.iwebit.app}"
{
    printf 'IWEBIT_ZTNA_RELAY_SIGNING_KEY=%q\n' "${IWEBIT_ZTNA_RELAY_SIGNING_KEY}"
    printf 'IWEBIT_ZTNA_RELAY_LISTEN=127.0.0.1:9100\n'
    printf 'IWEBIT_ZTNA_RELAY_NAME=%q\n' "${relay_name}"
    printf 'IWEBIT_ZTNA_RELAY_DATA_DIR=%q\n' "${DATA_DIR}"
    printf 'IWEBIT_ZTNA_CONTROL_PLANE_URL=%q\n' "${control_plane_url}"
    printf 'IWEBIT_ZTNA_RELAY_API_KEY=%q\n' "${IWEBIT_ZTNA_RELAY_API_KEY}"
    printf 'IWEBIT_ZTNA_RELAY_AUTO_UPDATE=true\n'
    printf 'IWEBIT_ZTNA_GITHUB_REPOSITORY=%q\n' "${REPOSITORY}"
} > "${CONFIG_DIR}/relay.env"
chown root:"${SERVICE_USER}" "${CONFIG_DIR}/relay.env"
chmod 0640 "${CONFIG_DIR}/relay.env"

systemctl daemon-reload
systemctl enable --now iwebit-ztna-relay.service iwebit-ztna-relay-update.timer
systemctl --no-pager --full status iwebit-ztna-relay.service

echo
echo "Relay ${release_version} instalado em ${INSTALL_DIR}."
echo "Conclua DNS/TLS/Apache antes de expor ztna.iwebit.app em TCP 443."
