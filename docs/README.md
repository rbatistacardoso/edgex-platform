# Wiki do edgex-platform

Esta é a documentação "para gente" deste repositório: explica, em português e sem depender de conhecer o código, o que cada programa faz e como se trabalha com ele. Para a referência técnica curta (comandos, configuração), veja o [README](../README.md) na raiz e o README de cada programa.

## Em uma frase

Este repositório é **a oficina do software**: aqui se escrevem e testam os programas que nós mesmos fizemos para o EdgeX, e daqui eles são publicados, com número de versão, para os gateways usarem.

## Por onde começar

| Página | Para quem quer saber... |
|---|---|
| [Visão geral](VISAO-GERAL.md) | o que tem neste repositório e como ele se encaixa com o `edgex-fleet-config` |
| [Os programas](PROGRAMAS.md) | o que faz cada programa nosso: EtherNet/IP, texto (ASCII), config-sync e gravação no TimescaleDB |
| [Profiles](PROFILES.md) | o que é um profile, o catálogo de instrumentos e o que cada programa espera encontrar nele |
| [Ambiente de desenvolvimento](AMBIENTE-DEV.md) | como subir tudo no seu computador com equipamentos simulados e rodar o teste de ponta a ponta |
| [Versões e publicação](VERSOES.md) | como uma mudança vira uma imagem publicada e chega aos gateways |
| [Diagnóstico rápido](DIAGNOSTICO.md) | o que fazer quando os dados não estão chegando |

Páginas sobre um programa ou instrumento específico ficam perto dele:
- [Como funciona o device-ascii-stream](../device-services/device-ascii-stream/COMO-FUNCIONA.md)
- [Material de referência do MKS 937A](instruments/mks-937a/README.md)
- [Material de referência do R&S SML01](instruments/rs-sml01/README.md)
- [Material de referência do Keysight 33521A](instruments/agilent-33521a/README.md)

## Palavras que aparecem em todas as páginas

- **EdgeX:** o conjunto de programas de código aberto que roda nos gateways. Ele conversa com os equipamentos, organiza as leituras e as envia para fora.
- **Device service (programa de comunicação):** o programa que conversa com um tipo de equipamento, como "todos os CLPs EtherNet/IP".
- **App service:** um programa que pega as leituras dentro do EdgeX e faz algo com elas, como enviar para um banco.
- **Profile:** o "dicionário" de um tipo de equipamento: quais valores ele tem e onde cada um fica.
- **Simulador:** um programa pequeno que finge ser um equipamento, para testar sem o equipamento real.
- **Imagem:** o "pacote" pronto de um programa, com nome e versão (por exemplo `device-ethernetip:1.0.0`). É o que os gateways baixam.

## O mapa do repositório

```mermaid
flowchart TD
    R["edgex-platform"] --> DS["device-services/: programas de comunicação (EtherNet/IP, ASCII)"]
    R --> AS["app-services/: programas que levam os dados para fora (TimescaleDB)"]
    R --> CS["config-sync/: cadastra profiles e equipamentos; guarda o catálogo de profiles"]
    R --> SIM["simulators/: equipamentos de mentira (Modbus, EtherNet/IP, ASCII)"]
    R --> DEV["compose.dev.yaml e dev-config/: o ambiente de desenvolvimento"]
    R --> SC["scripts/smoke_test.sh: teste de ponta a ponta"]
    R --> MK["Makefile: testar, subir o ambiente, publicar versões"]
    R --> D["docs/: esta wiki"]
```
