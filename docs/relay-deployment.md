# Relay ZTNA — `ztna.iwebit.app`

O relay é o plano de dados comum. O Portal e `agent.iwebit.app` continuam a ser apenas plano de controlo. Clientes Windows e gateways Linux criam apenas ligações de saída TLS para este host.

## Firewall

| Direção | Porta | Finalidade |
| --- | --- | --- |
| Internet → `ztna.iwebit.app` | TCP 443 | WSS/HTTPS do relay |
| Internet → `ztna.iwebit.app` | TCP 80 (opcional) | redirect/ACME HTTP-01 |
| Localhost | TCP 9100 | relay Go; nunca publicar |

Não abrir portas de entrada nas empresas. DNS, NTP e saída TCP/443 devem estar disponíveis nos clientes e gateways.

## Instalação Ubuntu

1. Criar DNS `ztna.iwebit.app` e certificado TLS no Apache.
2. Instalar `proxy`, `proxy_http`, `proxy_wstunnel` e `headers` no Apache.
3. Criar o utilizador de sistema `iwebit-ztna`; instalar o binário em `/usr/local/lib/iwebit-ztna/iwebit-ztna-relay` com proprietário `root:iwebit-ztna` e modo `0750`.
4. Copiar `deploy/relay/relay.env.example` para `/etc/iwebit-ztna-relay/relay.env`, com modo `0640`, e definir uma chave aleatória de pelo menos 32 caracteres.
5. Configurar a mesma chave no Portal, em `ZTNA_RELAY_SIGNING_KEY`, e `ZTNA_RELAY_URL=wss://ztna.iwebit.app`.
6. Incluir `deploy/relay/ztna.iwebit.app.conf` apenas no VirtualHost de `ztna.iwebit.app`; validar com `apachectl -t` e reiniciar Apache.
7. Instalar/ativar `deploy/relay/iwebit-ztna-relay.service`.

O relay aceita tickets assinados, de curta duração e de utilização única. Não recebe passwords, tokens MFA, segredos das gateways nem decisões de permissões.
