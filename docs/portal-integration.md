# Integração com o iWebIT Portal

## Módulo de licenciamento

O ZTNA é um módulo nativo da plataforma iWebIT. O identificador estável do módulo é:

```text
ztna
```

O mesmo entitlement deve ser usado pelo Portal, billing, limites, suporte, auditoria e controlos de acesso. Não deve existir uma licença paralela apenas no Gateway.

O entitlement mínimo é:

```json
{
  "module": "ztna",
  "enabled": true,
  "status": "active",
  "expires_at": "2027-12-31T23:59:59Z",
  "limits": {
    "connectors": 5,
    "users": 50,
    "applications": 100
  }
}
```

O Portal deve validar o módulo antes de:

- criar ou aceitar um connector;
- emitir um token de enrollment;
- publicar uma aplicação;
- criar uma política;
- autorizar uma sessão;
- aceitar uma atualização de configuração.

## Contrato de API

Os caminhos abaixo são o contrato inicial entre o agente e o Portal:

- `GET /api/v1/tenants/{tenantId}/modules/ztna`
- `POST /api/v1/ztna/connectors/enrollment-tokens`
- `POST /api/v1/ztna/connectors/enroll`
- `POST /api/v1/ztna/connectors/{connectorId}/heartbeat`
- `GET /api/v1/ztna/connectors/{connectorId}/endpoint`
- `POST /api/v1/ztna/connectors/{connectorId}/revoke`

O endpoint de enrollment é excecionalmente autenticado por token de utilização única. Depois do enrollment, todas as chamadas do connector usam mTLS.

## Isolamento multi-tenant

O tenant deve ser obtido e validado pelo Portal, nunca aceite cegamente a partir do body enviado pelo agente. O `tenant_id` enviado no heartbeat serve apenas para correlação e diagnóstico.

O certificado do connector deve incluir uma identidade estável, por exemplo:

```text
spiffe://iwebit/tenant/{tenantId}/connector/{connectorId}
```

## IP dinâmico e endpoint

O Portal deve registar o endereço de origem observado na ligação HTTP/QUIC do connector. Não deve confiar num IP público reportado pelo agente.

O heartbeat deve atualizar:

- `observed_public_ip`;
- `observed_port`;
- `last_seen`;
- tipo de NAT, quando conhecido;
- revisão do endpoint;
- data de expiração do endpoint.

O agente/cliente deve usar `connector_id` como identidade estável. O IP é apenas informação de localização e deve ter TTL. O transporte preferencial é ligação de saída persistente ou Relay iWebIT.

## Revogação

A revogação deve:

1. marcar o connector como revoked no Portal;
2. invalidar o certificado;
3. invalidar sessões ativas;
4. impedir novo heartbeat autenticado;
5. manter o evento em auditoria.

## Dados mínimos de auditoria

- tenant;
- administrador ou utilizador;
- connector;
- aplicação;
- decisão allow/deny;
- timestamp UTC;
- endereço de origem;
- motivo da decisão;
- versão do agente;
- correlation ID.
