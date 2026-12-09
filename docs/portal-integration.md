# Integração com o iWebIT Portal

## Módulo de licenciamento

O ZTNA é um módulo nativo da plataforma iWebIT. O identificador técnico é \`ztna\`; no Portal Laravel o entitlement é representado por \`Tbl_Company.AddOnZ\`.

O Portal deve validar este módulo antes de emitir enrollment tokens, criar aplicações/políticas, aceitar alterações de configuração ou permitir sessões de acesso. O Gateway não possui uma licença independente.

## Enrollment

O administrador da empresa gera no Portal um token de utilização única. O instalador Linux recebe:

- URL inicial da API;
- token temporário;
- \`IDSync\` da empresa.

A API \`POST /api/v1/ztna/enroll\` valida o token, a validade da empresa, \`AddOnZ=1\` e o \`IDSync\`. A resposta contém a chave do connector e um segredo HMAC. O token é marcado como utilizado na mesma transação.

O Gateway guarda a credencial em ficheiro local com permissões 0600. O token nunca deve permanecer no ambiente depois do enrollment.

## Chamadas do Gateway

Depois do enrollment:

- \`GET /api/v1/ztna/connectors/{connectorKey}/config\`
- \`POST /api/v1/ztna/connectors/{connectorKey}/heartbeat\`
- \`POST /api/v1/ztna/connectors/{connectorKey}/audit\`

Cada pedido usa:

- \`X-IWebIT-Connector\`;
- \`X-IWebIT-Sync-ID\`;
- \`X-IWebIT-Timestamp\`;
- \`X-IWebIT-Nonce\`;
- \`X-IWebIT-Signature\`.

A assinatura é HMAC-SHA256 sobre:

\`\`\`text
id_sync.timestamp.nonce.raw_request_body
\`\`\`

O timestamp tem janela curta e o connector precisa de estar ativo no Portal. O Portal verifica sempre que o connector pertence à mesma empresa do \`IDSync\`.

## Configuração centralizada

Relay, ligação direta, intervalo de heartbeat, canal de release, aplicações atribuídas e políticas são guardados no Portal. O Gateway apenas faz cache operacional da resposta da API e volta a sincronizar regularmente.

O IP público não é enviado como autoridade pelo agente: o Portal usa o endereço observado no pedido HTTP. Isto permite operar com IP dinâmico, NAT e CGNAT.

## Revogação e auditoria

A revogação no Portal impede novos pedidos HMAC. Heartbeats, alterações de transporte, decisões e erros relevantes devem ser registados em \`Tbl_ZtnaAudit\`.

O dataplane/relay de tráfego é uma etapa posterior. Enquanto não estiver ativo, o estado de transporte reportado é \`pending\`.
