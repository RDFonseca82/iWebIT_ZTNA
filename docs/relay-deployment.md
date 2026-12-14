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

1. Criar DNS `ztna.iwebit.app` e permitir TCP 80/443 antes do certificado.
2. Gerar duas chaves diferentes: `ZTNA_RELAY_SIGNING_KEY` (tickets) e `ZTNA_RELAY_API_KEY` (telemetria). Ambas devem ter pelo menos 32 caracteres e só existem no Portal e no relay.
3. Configurar no Portal `ZTNA_RELAY_URL=wss://ztna.iwebit.app`, a chave de assinatura e a chave API; limpar a cache de configuração do Portal.
4. Executar o instalador da release, que valida `checksums.txt`, instala o binário, cria o utilizador restrito, `relay.env`, serviços e timer:

```bash
curl -fsSL https://raw.githubusercontent.com/RDFonseca82/iWebIT_ZTNA/main/deploy/relay/install.sh -o /tmp/iwebit-ztna-relay-install.sh
sudo -E env IWEBIT_ZTNA_RELAY_SIGNING_KEY='...' IWEBIT_ZTNA_RELAY_API_KEY='...' bash /tmp/iwebit-ztna-relay-install.sh
rm -f /tmp/iwebit-ztna-relay-install.sh
```

5. Instalar Apache/Certbot, emitir o certificado com `certbot certonly --standalone -d ztna.iwebit.app`, copiar `deploy/relay/ztna.iwebit.app.conf` para `/etc/apache2/sites-available/`, ativar os módulos `proxy proxy_http proxy_wstunnel headers ssl rewrite`, validar `apachectl -t` e ativar o site.
6. Validar `curl -fsS https://ztna.iwebit.app/healthz`, `systemctl status iwebit-ztna-relay` e `systemctl list-timers iwebit-ztna-relay-update.timer`.

## Atualização, telemetria e rollback

O timer consulta GitHub a cada seis horas, com atraso aleatório. Antes de substituir o binário compara o SHA-256 com `checksums.txt` e reinicia apenas `iwebit-ztna-relay`. Estado é enviado ao Portal a cada minuto; os logs são enviados a cada cinco minutos em lotes máximos de 50 eventos ou 64 KiB. A fila local é preservada quando o Portal está indisponível.

Para rollback, descarregue o binário e `checksums.txt` de uma tag específica, valide com `sha256sum -c`, instale em `/usr/local/lib/iwebit-ztna/iwebit-ztna-relay` e reinicie o serviço. A página **Administração da Plataforma → Relay ZTNA** contém o procedimento completo, incluindo diagnóstico e validação fim a fim.

O relay aceita tickets assinados, de curta duração e de utilização única. Não recebe passwords, tokens MFA, segredos das gateways nem decisões de permissões.
