# iWebIT ZTNA

Gateway Linux e agentes ZTNA da iWebIT.

Este repositório contém o agente Linux e o contrato do control plane integrado no Portal/API Laravel da iWebIT. O Portal é a autoridade de licenciamento, enrollment, configuração e auditoria.

## Fluxo implementado

1. O administrador ativa o módulo `AddOnZ` no licenciamento da empresa.
2. No Portal, gera um token de instalação de utilização única.
3. O técnico instala o Gateway Linux com o token e o `IDSync` da empresa.
4. A API valida token + IdSync, cria a credencial HMAC do connector e marca o token como utilizado.
5. O agente grava apenas a credencial emitida e lê heartbeat, relay, aplicações, políticas e auto-update pela API.
6. O Portal observa o IP de origem de cada heartbeat, permitindo empresas sem IP fixo, NAT ou CGNAT.
7. O binário verifica regularmente GitHub Releases e valida `checksums.txt` antes de atualizar.

O transporte de dados permanece `pending` nesta etapa; o relay/túnel de dados deve ser ativado quando a implementação do dataplane estiver concluída.

## Instalação do Gateway Linux

O Portal deve fornecer o token e o IdSync corretos. Exemplo:

```bash
sudo IWEBIT_ZTNA_CONTROL_PLANE_URL='https://portal.iwebit.pt' \
  IWEBIT_ZTNA_ID_SYNC='IDSYNC_DA_EMPRESA' \
  IWEBIT_ZTNA_ENROLLMENT_TOKEN='TOKEN_DE_USO_UNICO' \
  bash install.sh
```

Para utilizar diretamente o repositório:

```bash
curl -fsSL https://raw.githubusercontent.com/RDFonseca82/iWebIT_ZTNA/main/scripts/install.sh -o /tmp/iwebit-ztna-install.sh
sudo IWEBIT_ZTNA_CONTROL_PLANE_URL='https://portal.iwebit.pt' \
  IWEBIT_ZTNA_ID_SYNC='IDSYNC_DA_EMPRESA' \
  IWEBIT_ZTNA_ENROLLMENT_TOKEN='TOKEN_DE_USO_UNICO' \
  bash /tmp/iwebit-ztna-install.sh
rm -f /tmp/iwebit-ztna-install.sh
```

O instalador valida o checksum, instala o serviço systemd e remove o token temporário do ficheiro de ambiente depois do enrollment. O `IDSync` permanece apenas como identidade de sincronização da credencial; a configuração operacional vem do Portal.

## API do connector

- `POST /api/v1/ztna/enroll`
- `GET /api/v1/ztna/connectors/{connectorKey}/config`
- `POST /api/v1/ztna/connectors/{connectorKey}/heartbeat`
- `POST /api/v1/ztna/connectors/{connectorKey}/audit`

Depois do enrollment, estas chamadas usam os headers HMAC emitidos pelo Portal. O agente nunca recebe configuração de aplicações ou políticas através de ficheiros locais permanentes.

## Desenvolvimento

Requer Go 1.22 ou superior:

```bash
go test ./...
go vet ./...
```

As releases são publicadas por GitHub Actions e os binários são verificados pelo checksum. Antes de produção, deve ser acrescentada assinatura de release com Sigstore/cosign.

## Licenciamento

O identificador técnico do módulo é `ztna` e o Portal representa-o na tabela legada através de `Tbl_Company.AddOnZ`. O mesmo estado deve ser usado para billing, suporte, auditoria e controlos de acesso.

## Cliente Windows

A release Windows publica `iwebit-ztna_windows_amd64.zip`. O cliente pede username/password no terminal, exige MFA e lê do Portal apenas as aplicações autorizadas para o utilizador.

Variáveis mínimas:

```powershell
$env:IWEBIT_ZTNA_CONTROL_PLANE_URL='https://portal.iwebit.pt'
$env:IWEBIT_ZTNA_CONNECTOR_KEY='ztna_...'
$env:IWEBIT_ZTNA_USERNAME='utilizador-windows'
.\iwebit-ztna-client.exe
```

As contas Windows são criadas no Portal e usam obrigatoriamente Google Authenticator/TOTP ou SMS pela gateway SMS iWebIT.
