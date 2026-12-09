# edgex-platform

Este repositório contém o software que roda em cada gateway industrial, o computador que conversa com os equipamentos pela rede da planta. O gateway usa o EdgeX Foundry para ler medidas, enviar comandos e publicar as leituras para outros sistemas. Aqui ficam os programas próprios (drivers, ferramenta de configuração e exportador), a definição de quais serviços rodam juntos e um ambiente para testar tudo sem equipamento real.

O que este repositório **não** diz é quais equipamentos estão ligados a cada gateway. Isso é papel do repositório `edgex-fleet-config`, que usa as imagens publicadas aqui.

## Um exemplo: ler a pressão do canal 1

Suponha que você quer a pressão do canal 1 de um controlador de vácuo MKS 937A. Para o EdgeX, essa leitura se chama `Channel1Pressure`. O controlador não conhece esse nome: ele espera receber o texto `P1` e responde com algo como `1.20E-05`. Quem liga os dois nomes é o **profile** do equipamento, em [dev/profiles/mks-937a.yaml](dev/profiles/mks-937a.yaml):

```yaml
- name: "Channel1Pressure"
  attributes:
    readCommand: "P1"                          # o que enviar ao controlador
    readRegex: '^\s*([+-]?(?:\d+(?:\.\d*)?...' # como recortar o valor da resposta (abreviado)
  properties:
    valueType: "String"
    readWrite: "R"                             # só leitura
```

Quem usa o profile é o **driver** (no EdgeX, *device service*). Neste caso, o `device-ascii-stream` abre a conexão TCP, envia `P1`, aplica a expressão regular à resposta e devolve a leitura:

```mermaid
sequenceDiagram
    participant A as Aplicação
    participant C as core-command
    participant D as device-ascii-stream
    participant I as MKS 937A
    A->>C: quero Channel1Pressure de MKS-937A-01
    C->>D: repassa o pedido
    D->>D: profile: Channel1Pressure = "P1"
    D->>I: P1
    I-->>D: 1.20E-05
    D->>D: aplica readRegex
    D-->>C: Channel1Pressure = 1.20E-05
    C-->>A: leitura
```

O mesmo driver fala com qualquer outro instrumento de texto: basta um profile com os comandos que esse instrumento entende. Nada de um instrumento específico está escrito no código.

## Organizado por tipo de programa

```
edgex-platform/
├── device-services/          drivers próprios
│   ├── device-ethernetip/    PLCs Allen-Bradley (EtherNet/IP)
│   └── device-ascii-stream/  instrumentos que falam texto por TCP
├── app-services/
│   └── app-timescale-export/ grava leituras num banco TimescaleDB
├── config-sync/              valida e cadastra profiles e equipamentos
├── stack/                    o que roda num gateway e a versão (vai para a frota)
├── dev/                      camada de teste local: equipamentos e profiles de exemplo
├── simulators/               equipamentos falsos para o teste local
└── docs/                     wiki em português e decisões de arquitetura (adr/)
```

Cada pasta de programa tem o código em Go, os testes e um `Dockerfile`. Cada uma vira uma imagem.

## 1. O que roda num gateway

Todo gateway roda o mesmo [stack/compose.yaml](stack/compose.yaml). A maior parte dos serviços é do próprio EdgeX, usada sem modificação. Os programas próprios existem onde o EdgeX não tem uma peça pronta.

| Serviço | Origem | O que faz |
|---|---|---|
| `core-metadata` | EdgeX | Guarda o cadastro de profiles e equipamentos. |
| `core-command` | EdgeX | Recebe pedidos de leitura e escrita das aplicações e os repassa ao driver certo. |
| `core-data` | EdgeX | Guarda as leituras recebidas. |
| `core-keeper` | EdgeX | Guarda a configuração de cada serviço e sabe quem está no ar. |
| `postgres` | oficial | Banco interno do EdgeX (cadastro, leituras, configuração). |
| `mqtt-broker` | oficial | Barramento interno: é por ele que as leituras passam de um serviço para outro dentro do gateway. |
| `device-modbus` | EdgeX | Driver Modbus TCP, para medidores de energia e equipamentos parecidos. |
| `device-ethernetip` | **próprio** | Driver para ler e escrever tags em PLCs CompactLogix/ControlLogix. |
| `device-ascii-stream` | **próprio** | Driver genérico para instrumentos de texto, como no exemplo acima. |
| `edgex-config-sync` | **próprio** | Roda uma vez e termina: cadastra no `core-metadata` os profiles e equipamentos do gateway. |
| `app-mqtt-export` | EdgeX | Envia cada leitura para o broker MQTT da empresa. Sempre ligado. |
| `app-timescale-export` | **próprio** | Grava cada leitura num banco TimescaleDB. Opcional (profile `timescale`). |
| `rules-engine` | eKuiper | Motor de regras que analisa as leituras dentro do gateway. Opcional (profile `rules`). |

O caminho de uma leitura automática dentro do gateway:

```mermaid
flowchart LR
    EQ[Equipamento] <--> DRV[driver]
    DRV -->|leitura| BUS[(barramento interno<br/>mqtt-broker)]
    BUS --> CD[core-data]
    BUS --> MQ[app-mqtt-export] --> EXT[broker da empresa]
    BUS -.opcional.-> TS[app-timescale-export] -.-> DB[(TimescaleDB)]
    BUS -.opcional.-> EK[rules-engine]
```

### Por que cada programa próprio existe

- **`device-ethernetip`**: o EdgeX não tem driver EtherNet/IP. Este usa a biblioteca `gologix` e mantém uma sessão CIP aberta por PLC. Cada valor do profile aponta para uma tag do programa do PLC (`attributes.tagName`).
- **`device-ascii-stream`**: muitos instrumentos de laboratório (MKS 937A/937B, R&S SML01, Keysight 33521A) falam texto por TCP, muitas vezes por um conversor serial. O driver trata a conversa (terminador, tempo limite, endereço numa linha RS-485), e o profile diz o que enviar e como ler a resposta. A explicação em português, com diagramas, está em [COMO-FUNCIONA.md](device-services/device-ascii-stream/COMO-FUNCIONA.md).
- **`edgex-config-sync`**: os drivers não carregam equipamentos sozinhos (no `compose.yaml`, `DEVICE_PROFILESDIR` e `DEVICE_DEVICESDIR` estão vazios). O config-sync é a única porta de entrada: confere os arquivos (`validate`) e os cadastra no `core-metadata` (`sync`). O [README do edgex-fleet-config](https://github.com/rbatistacardoso/edgex-fleet-config) explica o passo a passo.
- **`app-timescale-export`**: o EdgeX não tem exportador para PostgreSQL. Este grava cada leitura com um `INSERT` definido na configuração, então o formato da tabela muda sem mexer no código.

## 2. Uma versão para tudo

A frota precisa saber exatamente quais programas e arquivos combinam. Por isso existe um número só, o `version` em [stack/manifest.yaml](stack/manifest.yaml) (hoje `1.0.0`). Esse número identifica:

- as quatro imagens próprias, publicadas como `<registry>/<nome>:<versão>`;
- as imagens oficiais do EdgeX fixadas no `compose.yaml` (hoje `4.0.2`);
- os arquivos de `stack/`, guardados pela tag Git `v<versão>`.

```mermaid
flowchart LR
    A["manifest.yaml:<br/>version = 1.1.0"] --> B["make test<br/>e commit"]
    B --> C["make release"]
    C --> D["4 imagens :1.1.0<br/>no registry"]
    C --> E["tag Git v1.1.0"]
    E --> F["git push origin v1.1.0"]
    D --> G["edgex-fleet-config:<br/>STACK_VERSION=1.1.0<br/>+ arquivos de stack/ que mudaram"]
```

O `make release` só roda com a árvore de trabalho limpa e só se a tag ainda não existir. Ele constrói as imagens, envia para o registry do GitLab deste projeto (`make registry` mostra o caminho) e cria a tag local.

Uma versão publicada nunca é reconstruída. Um gateway só baixa uma imagem que ainda não tem, então código novo com um número velho nunca chegaria aos gateways que já têm aquele número. Se o código mudou, ele ganha um número novo.

## 3. Testar sem equipamento

O teste local usa o **mesmo** `stack/compose.yaml` dos gateways e põe por cima uma segunda camada, [dev/compose.override.yaml](dev/compose.override.yaml). O Docker Compose junta os dois arquivos: o que a camada de teste declara substitui ou complementa o de produção, e todo o resto fica igual. Assim, um teste que passa aqui está testando a mesma combinação de serviços que roda na fábrica.

| O que a camada de teste muda | Para quê |
|---|---|
| `build:` nos programas próprios | as imagens são construídas a partir do código local, não baixadas |
| `modbus-sim`, `ethernetip-sim`, `ascii-sim` | três equipamentos falsos, um por driver |
| `edgex-config-sync` monta `dev/devices.yaml` e `dev/profiles/` | cadastra os equipamentos falsos em vez dos da frota |
| `external-mqtt-broker` | faz o papel do broker da empresa |
| `ui` em `http://localhost:4000` | console web do EdgeX, só no teste |
| [dev/dev.env](dev/dev.env) | identidade de teste (`lab-dev/bench-01/gw-01`) e versão `dev` |

Há uma diferença em relação ao gateway: aqui o `make up` já liga o profile `sync`, então o config-sync roda junto com os outros serviços, e não num passo separado depois.

Os profiles em `dev/profiles/` são **exemplos** e servem para o teste. Os profiles de produção ficam no `edgex-fleet-config` e podem evoluir por conta própria.

```bash
make test
make up
make smoke
```

O `make test` roda os testes de cada programa. O `make up` constrói e sobe tudo. O `make smoke` confere a cadeia inteira em cinco passos: o config-sync terminou sem erro; os três equipamentos estão cadastrados; cada driver lê e escreve no seu simulador; as leituras dos três chegam ao broker MQTT; e então declara o teste aprovado.

Para mandar as leituras a um broker de verdade, troque `make up` por `make up-remote MQTT_EXPORT_BROKER=tcp://broker.example.com:1883`. Ao terminar, `make down` para tudo e apaga os dados do teste.

## 4. O contrato com o edgex-fleet-config

| O edgex-platform entrega... | ...que o edgex-fleet-config usa como |
|---|---|
| imagens próprias com a versão do manifesto | o que o gateway baixa (`STACK_VERSION` no `fleet.env`) |
| `stack/compose.yaml` | o `compose.yaml` da raiz dele, copiado a cada versão |
| `stack/app-mqtt-export.yaml`, `app-timescale-export.yaml`, `rules.json` | os padrões dos exportadores e das regras |
| `config-sync validate` | a verificação que o lint dele roda em cada site antes do deploy |

As regras de validação moram aqui, em [config-sync/validate.go](config-sync/validate.go), ao lado dos drivers ([ADR-002](docs/adr/ADR-002-config-sync-owns-the-contract.md)). Quem escreveu o driver é quem sabe o que um profile precisa ter para ele funcionar, e a regra sai na mesma versão do driver. Ver também [ADR-001](docs/adr/ADR-001-one-stack-release.md), sobre lançar software e configuração juntos.

## Divisão de papéis

- **O `edgex-platform` fabrica as ferramentas:** drivers, exportadores e config-sync, todos na mesma versão.
- **O `edgex-fleet-config` diz onde e com o quê elas trabalham:** quais equipamentos estão em cada gateway.
- **O config-sync é a ponte:** lê a descrição da frota e a transforma em cadastro dentro do EdgeX.

## Comandos

Rode todos a partir da raiz do repositório.

| Para | Comando |
|---|---|
| Rodar os testes de todos os programas | `make test` |
| Subir o ambiente de teste com simuladores | `make up` |
| Conferir a cadeia inteira | `make smoke` |
| Subir enviando leituras a um broker real | `make up-remote MQTT_EXPORT_BROKER=tcp://...:1883` |
| Acompanhar os logs dos drivers e do config-sync | `make logs` |
| Parar e apagar os dados do teste | `make down` |
| Ver a versão e o caminho do registry | `make version`, `make registry` |
| Publicar a versão do manifesto | `make release`, depois `git push origin v<versão>` |

### Para acrescentar um driver

1. Inclua o serviço em [stack/compose.yaml](stack/compose.yaml), com `container_name: edgex-<serviceName>`.
2. Acrescente o nome em `ALLOWED_SERVICES` (no serviço `edgex-config-sync`) e em `device_services` no [manifesto](stack/manifest.yaml).
3. Escreva em [config-sync/validate.go](config-sync/validate.go) as verificações dos atributos que o driver espera, com um teste, na mesma mudança. Assim a frota pega um profile errado antes do deploy.

## Para ir mais fundo

A [wiki em `docs/`](docs/README.md) detalha cada assunto: [visão geral](docs/VISAO-GERAL.md), [os programas](docs/PROGRAMAS.md), [profiles](docs/PROFILES.md), [configuração](docs/CONFIGURACAO.md), [ambiente de teste](docs/AMBIENTE-DEV.md), [versões](docs/VERSOES.md), [procedimentos](docs/PROCEDIMENTOS.md) e [diagnóstico](docs/DIAGNOSTICO.md). Cada programa tem também seu README técnico: [device-ascii-stream](device-services/device-ascii-stream/README.md), [device-ethernetip](device-services/device-ethernetip/README.md), [app-timescale-export](app-services/app-timescale-export/README.md) e [config-sync](config-sync/README.md).
