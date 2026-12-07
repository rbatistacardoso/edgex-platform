# Versões e publicação

Esta página explica como uma mudança no código vira uma imagem publicada e chega aos gateways, e por que as regras são essas. Volte à [página inicial](README.md) para os outros assuntos.

## A regra: uma versão publicada nunca é refeita

Cada imagem tem nome e versão, como `device-ethernetip:1.0.0`. Depois de publicada, aquela versão nunca é construída de novo. Se o programa mudou, ele ganha um número novo.

O motivo: os gateways só baixam uma imagem se ainda não tiverem uma com aquele nome e versão. Se a `1.0.0` fosse refeita com código novo, quem já tem a `1.0.0` antiga nunca baixaria a nova, e a frota ficaria com programas diferentes sob o mesmo número, sem ninguém perceber.

## Como publicar

Com o código testado e tudo commitado:

```bash
make release VERSION=1.1.0
```

```mermaid
flowchart TD
    A{"Tudo commitado?"} -- não --> X["Para: commite primeiro"]
    A -- sim --> B{"Essa versão já foi publicada?"}
    B -- sim --> Y["Para: escolha outro número"]
    B -- não --> C["Constrói as quatro imagens com essa versão"]
    C --> D["Envia para o registry"]
    D --> E["Marca o commit com a etiqueta v1.1.0"]
```

As quatro imagens publicadas juntas, sempre com o mesmo número, são: `device-ethernetip`, `device-ascii-stream`, `edgex-config-sync` e `app-timescale-export`.

Depois:
1. Envie a etiqueta para o GitLab (`git push origin v1.1.0`).
2. No `edgex-fleet-config`, troque as versões no `compose.yaml`.
3. Faça o deploy em um gateway primeiro e, se tudo der certo, no resto.

## Qual número escolher

O formato é `maior.menor.correção`:
- **correção** (`1.0.0` → `1.0.1`): corrigiu um problema sem mudar como se usa;
- **menor** (`1.0.0` → `1.1.0`): acrescentou algo, e o que já funcionava continua funcionando igual;
- **maior** (`1.0.0` → `2.0.0`): algo que já existia mudou de um jeito que exige mudar profiles ou configuração.

## Um cuidado do app-timescale-export

O store-and-forward do EdgeX guarda seus dados em tabelas que têm versão, e só funciona se o programa souber a versão da biblioteca do EdgeX com que foi construído. Sem essa informação, ele acha que as tabelas são "de uma versão mais nova" e o store-and-forward não inicia: nenhuma leitura é gravada.

Isso aconteceu no primeiro teste de ponta a ponta. A construção da imagem (o `Dockerfile` do programa) agora lê essa versão do `go.mod` e a grava no programa automaticamente, e `make release` grava também o número da versão do próprio programa. Se um dia a imagem for construída de outro jeito, essas duas informações precisam continuar sendo passadas.
