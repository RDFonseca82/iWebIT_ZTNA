# iWebIT ZTNA

Gateway Linux e agentes ZTNA da iWebIT.

Este repositório contém a base das fases 1, 2 e 3:

- arquitetura e contratos de integração com o iWebIT Portal;
- modelo de licenciamento como módulo `ztna`;
- provisionamento inicial através do IdSync de cada empresa;
- agente Linux com heartbeat, enrollment, estado do conector e atualização regular através do GitHub Releases.

## Estado

A implementação atual é uma base inicial de control plane/agent. O túnel de dados e o Relay serão acrescentados na fase seguinte. O agente foi desenhado para usar ligação de saída, suportando empresas sem IP fixo, NAT e CGNAT.

## Princípios

1. Cada empresa é um tenant isolado.
2. O Portal é a autoridade de configuração, licença e identidade.
3. O agente gera a sua chave localmente e nunca recebe uma chave privada do Portal.
4. O endpoint atual é descoberto pelo Portal; o transporte deve preferir túnel de saída/Relay.
5. O acesso é `deny by default`.
6. Os binários publicados no GitHub devem ser verificados por checksum e, antes de produção, por assinatura de release.

## Estrutura

- `cmd/iwebit-ztna`: processo do agente Linux.
- `internal/config`: configuração local.
- `internal/controlplane`: cliente do Portal.
- `internal/agent`: ciclo de enrollment e heartbeat.
- `internal/updates`: atualização a partir de GitHub Releases.
- `docs/portal-integration.md`: contrato entre este repositório e o Portal.
- `docs/id-sync.md`: fluxo de provisionamento IdSync.
- `api/openapi.yaml`: contrato HTTP inicial.

## Execução local

Requer Go 1.22 ou superior:

```bash
go run ./cmd/iwebit-ztna
```

Variáveis mínimas:

```text
IWEBIT_ZTNA_CONTROL_PLANE_URL=https://portal.example.com
IWEBIT_ZTNA_ENROLLMENT_TOKEN=<token-de-utilizacao-unica>
```

Nunca colocar tokens permanentes em imagens, scripts ou repositórios.

## Licenciamento

O Portal deve expor o módulo `ztna` no catálogo de módulos e verificar a licença antes de:

- criar ou ativar conectores;
- emitir tokens de enrollment;
- publicar aplicações;
- permitir sessões de acesso.

O contrato está documentado em `docs/portal-integration.md`.
