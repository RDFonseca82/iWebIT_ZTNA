#!/usr/bin/env bash
# Updates an enrolled iWebIT ZTNA Linux gateway without changing its IdSync,
# credentials, enrollment token or systemd configuration.
set -Eeuo pipefail

readonly REPOSITORY="${IWEBIT_ZTNA_GITHUB_REPOSITORY:-RDFonseca82/iWebIT_ZTNA}"
readonly REQUESTED_VERSION="${IWEBIT_ZTNA_VERSION:-latest}"
readonly INSTALL_PATH="/usr/bin/iwebit-ztna"
readonly SERVICE_NAME="iwebit-ztna"

fail() { echo "Erro: $*" >&2; exit 1; }

[[ ${EUID} -eq 0 ]] || fail "Execute como root: sudo bash update-linux.sh"
command -v curl >/dev/null 2>&1 || fail "curl é obrigatório."
command -v sha256sum >/dev/null 2>&1 || fail "sha256sum é obrigatório."
[[ -x "${INSTALL_PATH}" ]] || fail "A gateway ZTNA não está instalada em ${INSTALL_PATH}."

case "$(uname -m)" in
    x86_64) architecture="amd64" ;;
    aarch64|arm64) architecture="arm64" ;;
    *) fail "Arquitetura não suportada: $(uname -m)" ;;
esac

version="${REQUESTED_VERSION}"
if [[ "${version}" == "latest" ]]; then
    version="$(curl --fail --silent --show-error -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/${REPOSITORY}/releases/latest" | sed -n 's/.*"tag_name": "\([^"]*\)".*/\1/p' | head -n 1)"
    [[ -n "${version}" ]] || fail "Não foi encontrada uma release ZTNA."
fi

asset="iwebit-ztna_linux_${architecture}.tar.gz"
base_url="https://github.com/${REPOSITORY}/releases/download/${version}"
temporary_dir="$(mktemp -d)"
backup_path="${temporary_dir}/iwebit-ztna.previous"
trap 'rm -rf "${temporary_dir}"' EXIT

curl --fail --location --silent --show-error "${base_url}/${asset}" -o "${temporary_dir}/${asset}"
curl --fail --location --silent --show-error "${base_url}/checksums.txt" -o "${temporary_dir}/checksums.txt"
expected="$(awk -v asset="${asset}" '$2 ~ ("(^|/)" asset "$") { print $1; exit }' "${temporary_dir}/checksums.txt")"
[[ "${expected}" =~ ^[a-fA-F0-9]{64}$ ]] || fail "Não foi encontrado um SHA-256 válido para ${asset}."
actual="$(sha256sum "${temporary_dir}/${asset}" | awk '{print $1}')"
[[ "${actual}" == "${expected,,}" ]] || fail "Checksum inválido: a gateway não foi alterada."

tar -xzf "${temporary_dir}/${asset}" -C "${temporary_dir}"
[[ -f "${temporary_dir}/iwebit-ztna" ]] || fail "A release não contém o binário da gateway."
cp --preserve=mode,ownership,timestamps "${INSTALL_PATH}" "${backup_path}"
install -o root -g root -m 0755 "${temporary_dir}/iwebit-ztna" "${INSTALL_PATH}"

if ! systemctl restart "${SERVICE_NAME}"; then
    install -o root -g root -m 0755 "${backup_path}" "${INSTALL_PATH}"
    systemctl restart "${SERVICE_NAME}" || true
    fail "A nova versão não iniciou; a versão anterior foi restaurada. Consulte: journalctl -u ${SERVICE_NAME} -n 100 --no-pager"
fi

# Bootstrap the independent update timer for gateways installed before it
# existed.  Future checks run even if the connector cannot contact the Portal
# or relay during its normal startup.
raw_url="https://raw.githubusercontent.com/${REPOSITORY}/main/deploy/gateway"
curl --fail --location --silent --show-error "${raw_url}/iwebit-ztna-update.service" \
  -o /etc/systemd/system/iwebit-ztna-update.service
curl --fail --location --silent --show-error "${raw_url}/iwebit-ztna-update.timer" \
  -o /etc/systemd/system/iwebit-ztna-update.timer
chmod 0644 /etc/systemd/system/iwebit-ztna-update.service /etc/systemd/system/iwebit-ztna-update.timer
systemctl daemon-reload
systemctl enable --now iwebit-ztna-update.timer

echo "Gateway ZTNA atualizada para ${version}."
systemctl --no-pager --full status "${SERVICE_NAME}"
