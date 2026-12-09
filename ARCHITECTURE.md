# Arquitetura inicial

```text
[IdSync da empresa]
          |
          v
[iWebIT Portal / licensing / policy]
          |
          +---- HTTPS enrollment + mTLS heartbeat ---- [Linux ZTNA Connector]
          |                                              |
          +---- endpoint registry / relay discovery -----+
```

## Fase 1

- arquitetura multi-tenant;
- módulo `ztna` no licenciamento;
- contrato Portal/agent;
- IdSync enrollment;
- endpoint registry com IP/porta observados.

## Fase 2

- API do control plane;
- emissão e rotação de certificados;
- relay/rendezvous;
- políticas e aplicações;
- observabilidade e auditoria.

## Fase 3

- instalador Linux;
- serviço systemd;
- enrollment por token;
- heartbeat;
- atualização regular por GitHub Releases.

## Regra de transporte

O IP dinâmico não é a identidade do connector. O connector mantém uma ligação de saída para o Portal/Relay; o endpoint publicado no Portal é um registo com TTL e revisão. O cliente deve tentar o caminho direto quando permitido e fazer fallback para Relay.

## Regra de atualização

O agente verifica GitHub Releases no intervalo configurado, valida o checksum SHA-256 do asset da sua arquitetura e substitui o binário de forma atómica. Antes de produção deve ser adicionada verificação de assinatura de release, por exemplo Sigstore/cosign com chave pública embebida no agente.
