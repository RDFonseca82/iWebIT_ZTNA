# Releases e auto update

O agente verifica periodicamente o GitHub Releases deste repositório. O asset esperado é:

- `iwebit-ztna_linux_amd64.tar.gz`;
- `iwebit-ztna_linux_arm64.tar.gz`;
- `checksums.txt`.

A versão é publicada através de uma tag `vX.Y.Z`. O agente compara a tag com a versão embutida no binário, descarrega apenas o asset da sua arquitetura, valida SHA-256 e substitui o executável de forma atómica.

O update é regular, não depende de um cron externo e continua a funcionar através do serviço systemd. O intervalo predefinido é de seis horas.

Antes de produção, o workflow deve acrescentar:

1. assinatura Sigstore/cosign dos assets;
2. verificação da assinatura no agente com chave pública embebida;
3. canal `stable`/ `beta`;
4. rollout gradual por tenant;
5. possibilidade de bloquear uma versão no Portal;
6. janela de manutenção e rollback para a versão anterior.

A atualização não deve ser permitida se o módulo `ztna` estiver suspenso? A decisão recomendada é permitir apenas atualizações de segurança e bloquear alterações de configuração/licença; esta política deve ser confirmada no Portal.
