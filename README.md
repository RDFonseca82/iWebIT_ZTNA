# iWebIT ZTNA

Gateway Linux e agentes ZTNA da iWebIT.

O Portal é a autoridade de licenciamento, enrollment, configuração, MFA, auditoria e atualizações. O endpoint do control plane é fixo em:

`https://agent.iwebit.app/`

## Instalação do Gateway Linux

1. No Portal, o administrador gera um token de instalação de utilização única.
2. O técnico usa o token e o IdSync da empresa no servidor Linux.
3. A API valida ambos e cria a credencial HMAC do gateway.
4. O Portal apresenta a gateway como pendente até um administrador a aprovar.
5. Depois da aprovação, o gateway lê a configuração operacional através da API.

Exemplo:

```bash
curl -fsSL "https://raw.githubusercontent.com/RDFonseca82/iWebIT_ZTNA/main/scripts/install.sh" -o /tmp/iwebit-ztna-install.sh && \
sudo IWEBIT_ZTNA_ID_SYNC='IDSYNC_DA_EMPRESA' IWEBIT_ZTNA_ENROLLMENT_TOKEN='TOKEN_DE_USO_UNICO' \
  bash /tmp/iwebit-ztna-install.sh && rm -f /tmp/iwebit-ztna-install.sh
```

O instalador valida `checksums.txt`, cria o serviço systemd e remove o token depois do enrollment. Não são necessárias portas de entrada: a gateway usa TCP 443 de saída para `agent.iwebit.app`. A infraestrutura também deve permitir DNS (UDP/TCP 53), NTP (UDP 123, recomendado) e a comunicação da gateway com as portas internas das aplicações configuradas.

## Logs operacionais

A gateway Linux e o Agente ZTNA registam localmente eventos de utilização, erros, autenticação, heartbeat e atualização. Os eventos são guardados num ficheiro local protegido e enviados para o Portal em lotes periódicos, normalmente a cada cinco minutos, até 100 eventos por envio. Se o Portal estiver indisponível, a fila permanece local para nova tentativa.

No Portal, os logs podem ser consultados na página individual de cada gateway ou agente. Os endpoints batch são autenticados pelas credenciais próprias do componente:

- `POST /api/v1/ztna/connectors/{connectorKey}/logs`
- `POST /api/v1/ztna/client/logs`

## API do gateway

- `POST /api/v1/ztna/enroll`
- `GET /api/v1/ztna/connectors/{connectorKey}/config`
- `POST /api/v1/ztna/connectors/{connectorKey}/heartbeat`
- `POST /api/v1/ztna/connectors/{connectorKey}/audit`

## Cliente Windows

A release publica `iwebit-ztna_windows_amd64.msi` (recomendado) e `iwebit-ztna_windows_amd64.zip`. O MSI instala o agente em `C:\\Program Files\\iWebIT ZTNA`, pede o `IdSync` da empresa e grava-o no registo do Windows. No primeiro arranque, o agente regista o computador em `https://agent.iwebit.app/`; o administrador deve associá-lo a uma gateway no Portal.

Instalação silenciosa:

```powershell
msiexec /i iwebit-ztna_windows_amd64.msi /qn /norestart IDSYNC=IDSYNC_DA_EMPRESA
```

Depois, o agente usa o endpoint fixo, pede utilizador/password e exige Google Authenticator ou SMS antes de iniciar a sessão ZTNA.

Para desenvolvimento ou instalação manual:

```powershell
$env:IWEBIT_ZTNA_ID_SYNC='IDSYNC_DA_EMPRESA'
$env:IWEBIT_ZTNA_USERNAME='utilizador-windows'
.\iwebit-ztna-client.exe
```

## Desenvolvimento

Requer Go 1.22 ou superior:

```bash
go test ./...
go vet ./...
```

As releases são publicadas por GitHub Actions e os binários são verificados por checksum.
