# IdSync e provisionamento

O IdSync da empresa é a única origem autorizada para o provisionamento inicial. O Portal deve associar o resultado do IdSync ao tenant antes de emitir qualquer token.

## Fluxo

1. O administrador inicia a criação de um connector no Portal.
2. O Portal redireciona para o IdSync da empresa.
3. O IdSync devolve uma identidade autenticada e os claims da organização.
4. O Portal valida o issuer, audience, assinatura e associação ao tenant.
5. O Portal verifica o entitlement `ztna`.
6. É emitido um token de enrollment de utilização única, curto e limitado ao tenant.
7. O administrador executa o enrollment no Linux local.
8. O agente gera uma chave ECDSA P-256 localmente e envia apenas a chave pública/CSR.
9. O Portal emite o certificado do connector.
10. O token é consumido e deixa de ser válido.

## Claims mínimos

O adaptador IdSync deve normalizar, pelo menos:

- `sub`;
- `iss`;
- `aud`;
- `tenant_id` ou equivalente;
- `email`;
- `groups`;
- `amr`/MFA, quando disponível.

Se o IdSync não disponibilizar `tenant_id`, a associação deve ser feita por configuração explícita no Portal. Nunca deve ser inferida apenas pelo domínio de email.

## Segurança do token

- validade recomendada: 15 minutos;
- utilização única;
- associação a tenant e connector lógico;
- scope apenas `ztna:connector:enroll`;
- revogável;
- não guardar em logs;
- não incluir credenciais de longa duração.

## Decisões ainda necessárias

A implementação precisa confirmar:

- protocolo efetivo do IdSync: OIDC, SAML ou API própria;
- claims exatos por empresa;
- mecanismo de descoberta do endpoint do IdSync;
- política de MFA obrigatória;
- se o administrador pode delegar o enrollment a um técnico.
