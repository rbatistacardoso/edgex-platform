# Como uma mudança chega aos gateways?

A frota precisa saber exatamente quais programas e arquivos instalar juntos. Por isso o [manifesto](../stack/manifest.yaml) atribui um número à plataforma inteira. Esse número identifica as imagens próprias, o Compose e os arquivos de configuração. As versões das imagens oficiais do EdgeX já vêm fixadas no Compose.

Cada versão publicada deve continuar identificando o mesmo conteúdo. Um gateway que já baixou uma imagem pode reutilizar a cópia local. Se alguém substituir a imagem publicada sob o mesmo número, dois gateways que dizem usar a mesma versão poderão executar códigos diferentes.

## Escolha a versão e prepare a publicação

Use o formato `maior.menor.correção`. Aumente a correção para um conserto que mantém a forma de usar a plataforma. Aumente a menor ao acrescentar uma função compatível. Aumente a maior quando a frota precisar adaptar sua configuração para atualizar. A [decisão sobre a versão única](adr/ADR-001-one-stack-release.md) explica por que o stack, os arquivos compartilhados e as imagens andam juntos.

1. Atualize `version` no manifesto e confira o registry de destino. Execute os [testes locais](AMBIENTE-DEV.md) e faça commit da mudança. No commit que será publicado, `make version` deve mostrar o número escolhido.
2. Rode `make release`. O [Makefile](../Makefile) exige uma árvore de trabalho limpa e uma tag local ainda livre. Ele constrói e publica as imagens de `device-ethernetip`, `device-ascii-stream`, `edgex-config-sync` e `app-timescale-export` no registry deste projeto no GitLab (veja abaixo) e cria a tag local `vX.Y.Z`.
3. Envie a tag ao GitLab com `git push origin vX.Y.Z`, substituindo o exemplo pela versão publicada. No repositório `edgex-fleet-config`, mude `STACK_VERSION` no `fleet.env` para a versão nova. Se algum arquivo de `stack/` mudou (`compose.yaml`, `app-mqtt-export.yaml`, `app-timescale-export.yaml`, `rules.json`), copie-o para lá também. Registre tudo no mesmo commit e teste o deploy em um gateway antes de ampliar a atualização. Se a versão nova traz um recurso que algum profile vai usar, siga a ordem descrita em "Quando um profile depende de um programa novo", no `docs/DEPLOY.md` do `edgex-fleet-config`: primeiro a versão, depois o profile.

## Para onde as imagens são publicadas?

O GitLab dá a cada projeto um registry de imagens, e o endereço dele segue o caminho do projeto. Para este repositório, hoje, é `gitregistry.cnpem.br/rafael.cardoso/edgex-platform`, e cada imagem fica embaixo dele, como `.../edgex-platform/device-ascii-stream:1.0.0`.

Nenhum arquivo escreve esse caminho por inteiro. O [manifesto](../stack/manifest.yaml) guarda só o servidor (`registry_host`), e o [scripts/registry.sh](../scripts/registry.sh) completa com o caminho do projeto, lido do remote `origin`. Se o repositório mudar de lugar no GitLab (por exemplo, de uma conta pessoal para um grupo), o nome das imagens acompanha sem editar nada. Para conferir antes de publicar, rode `make registry`.

Dois jeitos de mudar o resultado, se precisar:
- `make release REGISTRY=outro/caminho` usa o caminho dado, do jeito que está;
- dentro do GitLab CI, o próprio GitLab informa o caminho do projeto (`CI_REGISTRY_IMAGE`), e ele é usado.

## Por que o exportador também registra a versão do SDK?

Quando o exportador precisa guardar eventos para tentar a entrega mais tarde, a biblioteca do EdgeX verifica a versão das tabelas usadas para isso. Sem saber com qual versão da biblioteca foi construído, o programa pode interpretar as tabelas como incompatíveis e falhar ao iniciar. O [Dockerfile do exportador](../app-services/app-timescale-export/Dockerfile) lê a versão do SDK no `go.mod` e grava essa informação no executável. O processo de publicação também fornece a versão do próprio programa. Preserve as duas se mudar o modo de construir a imagem.

[Início da wiki](README.md)
