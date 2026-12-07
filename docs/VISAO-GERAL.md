# Visão geral

Esta página explica o que existe neste repositório e como ele se relaciona com o `edgex-fleet-config`. Volte à [página inicial](README.md) para os outros assuntos.

## O EdgeX e o que nós acrescentamos

O EdgeX já vem com muita coisa pronta: o cadastro de equipamentos, o barramento interno, o envio por MQTT e programas de comunicação para protocolos comuns, como o Modbus. Usamos tudo isso **sem alterar**.

O que não existia pronto, nós escrevemos aqui:

```mermaid
flowchart LR
    subgraph pronto["Já vem com o EdgeX (usamos sem alterar)"]
        MB["device-modbus"]
        CORE["Cadastro, comandos, barramento, configuração"]
        MQ["Envio por MQTT"]
        RE["Serviço de regras (eKuiper)"]
    end
    subgraph nosso["Feito por nós (este repositório)"]
        EIP["device-ethernetip: CLPs Allen-Bradley"]
        ASC["device-ascii-stream: instrumentos que falam por texto"]
        CS["edgex-config-sync: cadastro automático a cada deploy"]
        TS["app-timescale-export: gravação no TimescaleDB"]
    end
```

| Programa | Por que precisamos dele |
|---|---|
| `device-ethernetip` | O EdgeX não tem um programa oficial para CLPs Allen-Bradley (CompactLogix) |
| `device-ascii-stream` | Instrumentos de laboratório, como os medidores de vácuo MKS, conversam por linhas de texto. Não há programa oficial para isso que seja configurável só pelo profile |
| `edgex-config-sync` | Sem ele, cada equipamento teria que ser cadastrado à mão pela API. Com ele, o cadastro segue um arquivo (`devices.yaml`) e é refeito a cada deploy |
| `app-timescale-export` | O EdgeX não tem um programa oficial que grave em PostgreSQL/TimescaleDB |

Cada um está explicado em [PROGRAMAS.md](PROGRAMAS.md).

## Dois repositórios, dois papéis

```mermaid
flowchart LR
    subgraph plat["edgex-platform (este)"]
        COD["Código e testes"]
        SIMS["Simuladores e ambiente de desenvolvimento"]
        CAT["Catálogo de profiles de instrumentos"]
        REL["make release"]
    end
    REG[("Registry de imagens")]
    subgraph fleet["edgex-fleet-config"]
        CMP["compose.yaml escolhe as versões"]
        CFG["Equipamentos e configuração de cada gateway"]
    end
    GW["Gateways"]
    COD --> REL --> REG --> GW
    CMP --> GW
    CFG --> GW
    CAT -. "copiado e adaptado quando útil" .-> CFG
```

- **Aqui** se escreve, testa e publica o software. Nada daqui vai para um gateway diretamente: só as imagens publicadas.
- O **edgex-fleet-config** decide qual versão de cada imagem os gateways usam e descreve os equipamentos de cada gateway.
- O **catálogo de profiles** daqui é um ponto de partida para quem usa os programas. Os profiles que rodam em produção vivem no `edgex-fleet-config` e podem ser diferentes de propósito.

## O caminho de uma mudança

```mermaid
flowchart LR
    A["Mudança no código"] --> B["make test"]
    B --> C["make up e make smoke: teste com simuladores"]
    C --> D["Commit"]
    D --> E["make release VERSION=x.y.z"]
    E --> F["edgex-fleet-config: troca a versão no compose.yaml"]
    F --> G["Deploy em um gateway, depois no resto"]
```

Os passos de teste estão em [AMBIENTE-DEV.md](AMBIENTE-DEV.md), e os de publicação em [VERSOES.md](VERSOES.md).
