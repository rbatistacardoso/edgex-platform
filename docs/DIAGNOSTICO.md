# Diagnóstico rápido: "os dados não estão chegando"

Roteiro para quem opera a plataforma, não para quem desenvolve os drivers. A primeira parte vale para qualquer device service. A segunda traz o que muda em cada um.

Os nomes de containers, portas e equipamentos são os do ambiente de desenvolvimento (`make up`). Em outro ambiente, troque pelos equivalentes.

## Por onde o dado passa

Quando um dado some, ele parou em algum ponto deste caminho. Diagnosticar é descobrir qual.

```mermaid
flowchart LR
    I[Instrumento ou CLP] -->|rede| DS[Device service<br/>ascii, ethernetip, modbus]
    DS -->|barramento interno<br/>edgex-mqtt-broker| CD[core-data]
    DS -->|barramento interno| EX[app-mqtt-export]
    EX -->|MQTT| BR[Broker externo]
```

Os passos abaixo seguem esse caminho, do instrumento para fora. Se um passo funciona, o problema está mais adiante.

## Parte 1: vale para todos os device services

### 1. Os containers estão de pé?

```bash
docker compose -f compose.dev.yaml ps
```

Todos devem estar `running`, menos o `edgex-config-sync`: ele roda uma vez, cadastra perfis e equipamentos, e termina. Precisa ter terminado com código 0. Se não, o log dele diz o motivo:

```bash
docker logs edgex-config-sync
```

### 2. O equipamento está cadastrado e liberado?

```bash
curl -s http://127.0.0.1:59881/api/v3/device/name/ASCII-Instrument-01
```

Se vier "not found", o equipamento não foi cadastrado (volte ao passo 1). Se existir, olhe dois campos:

| Campo | Valor esperado | Se estiver diferente |
|---|---|---|
| `adminState` | `UNLOCKED` | `LOCKED` foi bloqueado de propósito por alguém. O EdgeX recusa qualquer leitura |
| `operatingState` | `UP` | `DOWN` quer dizer que o EdgeX desistiu temporariamente do equipamento (veja o passo 7) |

### 3. Perguntar direto ao equipamento

Este é o teste mais útil, porque passa pelo caminho inteiro até o instrumento e devolve o erro na hora:

```bash
curl -s http://127.0.0.1:59882/api/v3/device/name/ASCII-Instrument-01/InstrumentTelemetry
```

- **Veio o valor:** o equipamento e o device service estão bem. O problema está depois, na exportação (passo 5).
- **Veio erro:** a mensagem diz o motivo. A Parte 2 explica as mensagens de cada device service.
- **Veio só `Request timeout`, depois de uns 5 segundos:** o EdgeX desistiu de esperar o device service, e o motivo real não aparece aqui. Ele está no log do serviço (passo 4). Acontece, por exemplo, quando o nome do instrumento demora a ser resolvido na rede.

### 4. Ler o log do device service

As leituras agendadas (AutoEvents) que falham aparecem no log do serviço, sempre com o mesmo começo:

```bash
docker logs --since 5m edgex-device-ascii-stream 2>&1 | grep -i "error\|warn"
```

```
AutoEvent - error occurs when reading resource InstrumentTelemetry: <motivo>
```

O `<motivo>` é o mesmo erro do passo 3. Os containers são `edgex-device-ascii-stream`, `edgex-device-ethernetip` e `edgex-device-modbus`. Para acompanhar todos ao vivo: `make logs`.

Quando o motivo é de rede, o final da mensagem já indica onde procurar:

| Mensagem | O que significa | Onde procurar |
|---|---|---|
| `connection refused` | A máquina responde, mas nada escuta naquela porta | Instrumento ou conversor serial-TCP desligado, porta errada |
| `lookup <nome>: ...` (seguido de `no such host` ou `i/o timeout`) | O nome do instrumento não foi encontrado na rede. O endereço nem chegou a ser tentado | Nome do host errado no cadastro, ou o container do instrumento/simulador não está rodando |
| `i/o timeout` (sem `lookup` antes) | Ninguém respondeu | Máquina desligada, cabo, firewall, IP errado |
| `no route to host` | A rede não sabe chegar lá | Rede, VLAN, rota |

### 5. Os dados estão saindo?

Se o passo 3 funciona mas o dado não chega ao destino, confira cada trecho.

Barramento interno (o que os device services publicam):

```bash
docker exec edgex-mqtt-broker mosquitto_sub -t 'edgex/events/#' -v -C 1 -W 15
```

Broker externo (o que o `app-mqtt-export` publica), quando o ambiente foi iniciado com `make up`:

```bash
docker exec external-mqtt-broker mosquitto_sub -t 'lab-dev/#' -v -C 1 -W 15
```

Se o barramento interno tem dados e o externo não, o problema está no `app-mqtt-export` ou no endereço do broker:

```bash
docker logs --since 5m edgex-app-mqtt-export
```

Com `make up-remote`, o endereço do broker é resolvido de dentro do container, então `localhost` não aponta para a sua máquina.

### 6. Separar "o instrumento caiu" de "o EdgeX não alcança o instrumento"

O teste mais confiável é sair da mesma posição de rede do device service. O comando abaixo abre um container temporário que enxerga a rede exatamente como o serviço enxerga:

```bash
docker run --rm --network container:edgex-device-ascii-stream busybox nc -zv -w 3 ascii-sim 9001
```

- **`bad address 'ascii-sim'`:** o nome não existe na rede do serviço. Confira o nome no cadastro e se o container do instrumento ou simulador está rodando.
- **Conectou:** a rede está bem. O problema está no instrumento (responde, mas não entende o comando) ou no cadastro (porta, protocolo, perfil).
- **Não conectou:** teste também da sua máquina (`nc -zv <ip> <porta>`). Se da sua máquina funciona e do container não, o problema está entre o Docker e a rede do instrumento, não no instrumento.

### 7. Ser avisado em vez de ir procurar

Os passos acima servem quando alguém já desconfia de algo. Sem configuração extra, um instrumento fora do ar continua aparecendo como `UP` para sempre, e os dados simplesmente param de chegar, em silêncio.

Todos os device services deste repositório usam o SDK do EdgeX, que pode marcar o equipamento como `DOWN` sozinho:

```yaml
Device:
  AllowedFails: 3          # após 3 leituras seguidas com falha, marca DOWN
  DeviceDownTimeout: 30    # enquanto DOWN, testa de novo a cada 30 s e volta para UP sozinho
```

Com isso, o estado aparece no passo 2, dá para montar um alerta simples ("algum equipamento está DOWN?") e o EdgeX para de insistir no equipamento caído, o que reduz o barulho no log.

**Situação atual:** nenhum device service deste repositório define esses campos, e o padrão do EdgeX é 0 (desligado). Para conferir num serviço rodando (troque o container e a porta):

```bash
docker run --rm --network container:edgex-device-ethernetip busybox \
  wget -qO- http://edgex-device-ethernetip:59902/api/v3/config | grep -oE '"(AllowedFails|DeviceDownTimeout)":[0-9]+'
```

## Parte 2: o que muda em cada device service

### device-ascii-stream (instrumentos de texto via TCP)

- **Tenta reconectar sozinho.** Uma tarefa em segundo plano tenta reconectar a cada 5 segundos e escreve um aviso a cada tentativa, mesmo sem nenhuma leitura agendada. É o sinal mais direto de instrumento fora:

  ```bash
  docker logs --since 5m edgex-device-ascii-stream 2>&1 | grep "connect failed"
  ```
  ```
  ascii-tcp "ASCII-Instrument-01" (ascii-sim:9001) connect failed: dial ascii-tcp ascii-sim:9001: connect: connection refused; retrying in 5s
  ```

  Quando volta: `ascii-tcp "ASCII-Instrument-01" connected to ascii-sim:9001`.
- **Erro rápido quando desconectado.** Se a última tentativa falhou há menos de 5 segundos, a leitura falha na hora com `not connected (reconnecting every 5s)`, sem esperar o tempo limite.
- **Resposta que não chega a tempo não derruba a conexão.** O erro é `i/o timeout`, mas a conexão continua aberta. Se só aparece timeout, sem `connect failed`, a rede está bem e o instrumento está lento ou não entende o comando.
- **Outros erros comuns.** Quando a conversa acontece, mas a resposta não serve:

  | Mensagem | Significado |
  |---|---|
  | `regex ... no match` | O instrumento respondeu algo fora do formato que o perfil espera. A resposta recebida aparece na mensagem |
  | `parse ... as Float32` (ou outro tipo) | O valor recortado não é um número. Comum em instrumento que devolve um texto de estado (`LO`, `OFF`) no lugar do valor |
  | `write ack mismatch` | Numa escrita, o instrumento respondeu algo diferente da confirmação esperada |

Mais detalhes em [COMO-FUNCIONA.md](../device-services/device-ascii-stream/COMO-FUNCIONA.md).

### device-ethernetip (CLPs CompactLogix)

- **Não tem reconexão em segundo plano.** A conexão só é tentada quando há uma leitura ou escrita. Com o CLP fora, não aparece aviso periódico próprio, só o erro de cada leitura agendada (passo 4):

  ```
  connect EtherNet/IP ethernetip-sim:44818 (slot 0): <motivo>
  ```
- **Cada leitura com o CLP fora espera o tempo limite inteiro** (`TimeoutMs`, 3 s no ambiente de desenvolvimento) antes de falhar. Com leituras a cada 3 s, o serviço passa quase o tempo todo esperando.
- **Qualquer erro de comunicação fecha a conexão**, e a próxima leitura abre uma nova.
- **Erros que não são de rede:**

  | Mensagem | Significado |
  |---|---|
  | `read tag "X" ...` | A conexão abriu, mas a tag não foi lida: nome errado, tag inexistente no programa do CLP, ou tipo diferente do perfil |
  | `invalid CIP slot` | O `Slot` do cadastro é inválido. Em CompactLogix costuma ser 0 |
  | `unsupported EtherNet/IP valueType` | O perfil usa um tipo que o driver não aceita. Hoje são aceitos Bool, Int16, Int32 e Float32 |

### device-modbus (medidores e equipamentos Modbus TCP)

Usa a imagem oficial do EdgeX (`edgexfoundry/device-modbus`), não código deste repositório. Os passos 1 a 7 valem normalmente, e as falhas aparecem no log como `AutoEvent - error occurs when reading resource ...`.

Dois pontos do cadastro (`dev-config/devices.yaml`) costumam causar erro:

- **`UnitID`:** o endereço do escravo Modbus. Se estiver errado, a rede funciona, mas o equipamento não responde ou responde com exceção.
- **`Timeout`:** em segundos, não em milissegundos como nos outros dois serviços.
