# Ambiente de desenvolvimento

Esta página explica como subir o EdgeX completo no seu computador, com equipamentos simulados, e como rodar os testes. Volte à [página inicial](README.md) para os outros assuntos.

## O que sobe

`make up` liga, no seu computador, um EdgeX parecido com o de um gateway, mas com duas diferenças: os nossos programas são construídos na hora a partir do código desta pasta, e os equipamentos são simuladores.

```mermaid
flowchart LR
    subgraph sims["Simuladores"]
        MS["modbus-sim"]
        ES["ethernetip-sim"]
        AS["ascii-sim"]
    end
    subgraph edgex["EdgeX de desenvolvimento"]
        DS["Programas de comunicação (construídos do código local)"]
        BUS(("Barramento interno"))
        MQ["app-mqtt-export"]
    end
    EXT["external-mqtt-broker: imita o broker da empresa"]
    MS --> DS
    ES --> DS
    AS --> DS
    DS --> BUS --> MQ --> EXT
```

Os equipamentos de teste estão em `dev-config/devices.yaml`, e os profiles deles em `config-sync/profiles/`.

## Os comandos

Rodar os testes de cada programa (não precisa do EdgeX ligado):

```bash
make test
```

Ligar o ambiente:

```bash
make up
```

Rodar o teste de ponta a ponta:

```bash
make smoke
```

Acompanhar os logs dos nossos programas:

```bash
make logs
```

Desligar e apagar tudo, inclusive o banco:

```bash
make down
```

## O teste de ponta a ponta (`make smoke`)

Ele confere o caminho inteiro, do simulador até o broker "externo", para os três tipos de comunicação:

```mermaid
flowchart TD
    A["1. O config-sync terminou sem erro"] --> B["2. Os três equipamentos estão cadastrados"]
    B --> C["3. Lê e escreve em cada um (Modbus, EtherNet/IP, texto)"]
    C --> D["4. As leituras automáticas chegaram ao broker externo"]
    D --> E["5. Teste aprovado"]
```

Se um passo falha, o teste para ali e mostra o motivo. O roteiro para investigar está em [DIAGNOSTICO.md](DIAGNOSTICO.md).

## Os dois brokers MQTT

| Broker | Papel | Endereço no seu computador |
|---|---|---|
| `external-mqtt-broker` | Imita o broker da empresa, para onde o `app-mqtt-export` envia | `localhost:1883` |
| `mqtt-broker` | O barramento interno do EdgeX, útil para ver o que os programas publicam | `localhost:1884` |

Para enviar para um broker real em vez do de imitação:

```bash
make up-remote MQTT_EXPORT_BROKER=tcp://broker.exemplo.com:1883
```

O endereço é resolvido de dentro do container, então `localhost` não aponta para o seu computador. Rode `make down` antes de trocar entre os dois modos.

## E o app-timescale-export?

Ele não faz parte deste ambiente, porque precisa de um banco TimescaleDB. Os testes dele (`make test`) não precisam de banco. Para testá-lo de ponta a ponta, use o `make` do `edgex-fleet-config` com o programa opcional `timescale` ligado e um TimescaleDB de teste (o roteiro está no `TODO.md` de lá).

## Ambiente de desenvolvimento ou "rodar um gateway"?

| | `make up` aqui | `make run` no `edgex-fleet-config` |
|---|---|---|
| Para quê | Desenvolver e testar os programas | Ver um gateway de verdade funcionando antes do deploy |
| Equipamentos | Simuladores | Os do site escolhido (os reais, que normalmente não estão na sua rede) |
| Programas | Construídos do código local | Construídos daqui, com os nomes e versões que o gateway usa |

Os dois usam os mesmos nomes de containers, então só um pode estar ligado de cada vez.
