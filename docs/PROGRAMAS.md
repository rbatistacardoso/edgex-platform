# Os programas

Esta página explica, programa por programa, o que cada um faz e como se comporta quando algo dá errado. Volte à [página inicial](README.md) para os outros assuntos. Os detalhes de configuração ficam no README de cada programa.

## Onde cada programa entra

```mermaid
flowchart LR
    EQ["Equipamentos"] --> EIP["device-ethernetip"]
    EQ --> ASC["device-ascii-stream"]
    EQ --> MB["device-modbus (oficial)"]
    EIP --> BUS(("Barramento interno"))
    ASC --> BUS
    MB --> BUS
    BUS --> TS["app-timescale-export"]
    BUS --> MQ["app-mqtt-export (oficial)"]
    TS --> DB[("TimescaleDB")]
    CS["edgex-config-sync"] -- "cadastra profiles e equipamentos" --> MD["Cadastro do EdgeX"]
    MD -.-> EIP
    MD -.-> ASC
    MD -.-> MB
```

Os programas de comunicação perguntam ao cadastro quais equipamentos devem atender. O config-sync preenche esse cadastro. O app-timescale-export pega as leituras do barramento e grava no banco.

## device-ethernetip: CLPs Allen-Bradley

Conversa com CLPs CompactLogix pela rede (EtherNet/IP), lendo e escrevendo **tags** do programa do CLP pelo nome.

- **O que o profile diz:** para cada valor, o nome da tag (`tagName`) e o tipo. Tipos aceitos: verdadeiro/falso (`Bool`), inteiros (`Int16`, `Int32`) e número com vírgula (`Float32`). O tipo precisa ser o mesmo da tag no CLP; se não for, a leitura falha.
- **O que o cadastro do equipamento diz:** endereço (`Host`), porta (padrão 44818), slot da CPU no rack (padrão 0) e tempo limite (padrão 3 s).
- **Conexão:** uma conexão por CLP, aberta na primeira leitura e reaproveitada. Se uma leitura falhar por problema de comunicação, a conexão é fechada e a próxima leitura abre uma nova. Um erro de configuração (tipo errado, por exemplo) não derruba a conexão.
- **Uma conversa por vez:** pedidos para o mesmo CLP esperam a vez; CLPs diferentes são atendidos ao mesmo tempo.

## device-ascii-stream: instrumentos que falam por texto

Conversa com instrumentos que recebem uma linha de texto (como `P1`) e respondem com outra (como `1.20E-05`), diretamente pela rede ou por um conversor serial-rede.

O programa não sabe nada de nenhum instrumento: o profile diz **o que enviar** e **como recortar o valor da resposta**. Para um instrumento novo, basta um profile novo.

A explicação completa, com diagramas, está em [Como funciona o device-ascii-stream](../device-services/device-ascii-stream/COMO-FUNCIONA.md). Os pontos principais:
- Uma conexão por instrumento, que fica aberta. Se cair, é refeita sozinha em segundo plano a cada 5 segundos.
- Uma conversa por vez com cada instrumento, para as respostas nunca se misturarem.
- Uma resposta que demora demais fecha a conexão, para que ela não seja confundida com a resposta do próximo comando.
- Escritas nunca são repetidas automaticamente.

## device-modbus: o programa oficial

Não está neste repositório: usamos o programa oficial do EdgeX, sem alteração. Ele lê e escreve registradores Modbus TCP (a fonte de íons do acelerador usa ele). Temos aqui apenas um simulador Modbus para testes e um profile de exemplo no catálogo.

## edgex-config-sync: o cadastro automático

É um programa que roda uma vez a cada deploy e termina. Ele faz o cadastro do EdgeX ficar igual aos arquivos do `edgex-fleet-config`.

```mermaid
flowchart TD
    W["Espera o cadastro do EdgeX responder (até 120 s)"] --> P["Envia todos os profiles (cria os novos, atualiza os existentes)"]
    P --> S["Espera cada programa de comunicação usado se apresentar"]
    S --> D["Compara o cadastro com o devices.yaml"]
    D --> C["Cria os equipamentos que faltam"]
    D --> U["Atualiza os que mudaram"]
    D --> X["Apaga os que saíram do arquivo"]
    C --> F["Termina com sucesso"]
    U --> F
    X --> F
```

- **Ele só apaga o que ele mesmo criou.** Todo equipamento cadastrado por ele ganha a etiqueta `fleet-managed`. Um equipamento cadastrado à mão, sem essa etiqueta, nunca é apagado.
- **Lista vazia é recusada.** Se o `devices.yaml` não tiver nenhum equipamento, ele para com erro em vez de apagar todos, a não ser que isso seja pedido de propósito (`ALLOW_EMPTY_DEVICE_LIST=true`).
- **Ele reporta o próprio erro.** Se algo não responder em 120 segundos, ele desiste e diz o que estava esperando. O deploy espera um pouco mais que isso de propósito, para a mensagem dele aparecer.
- Um profile rejeitado pelo cadastro (por exemplo, com um número escrito entre aspas) faz o config-sync falhar com a mensagem do EdgeX.

## app-timescale-export: gravação no banco

Pega cada leitura que passa pelo barramento e grava no PostgreSQL/TimescaleDB. É um app service: não conversa com equipamentos, só com o barramento e com o banco.

- **O formato da tabela não está no código.** Quem usa escreve o comando de gravação (`InsertSQL`, com lacunas `$1`, `$2`...) e a lista do que vai em cada lacuna (`Columns`: hora, equipamento, valor etc.). Mudou a tabela, muda-se só a configuração.
- **Confere a configuração ao iniciar.** Se o número de lacunas não bater com a lista de colunas, ou se uma coluna tiver um nome desconhecido, ele se recusa a iniciar, com a explicação no log.
- **Uma leitura por linha.** Todas as leituras de um mesmo evento vão juntas, numa transação: ou entram todas, ou nenhuma.
- **Banco fora do ar:** o programa continua de pé. Cada evento que não conseguiu gravar vai para o **store-and-forward** do EdgeX: fica guardado no banco do próprio gateway e é reenviado a cada 30 segundos, até dar certo. Isso foi testado com uma queda de 30 segundos do banco: nada se perdeu.
- **Filtros opcionais:** pode gravar só alguns equipamentos ou alguns valores.

A configuração de produção, e a explicação do store-and-forward para quem opera, ficam no `edgex-fleet-config` (`docs/DADOS.md`). A referência técnica está no [README do programa](../app-services/app-timescale-export/README.md).

## Simuladores

| Simulador | Finge ser | Usado por |
|---|---|---|
| `modbus-sim` | Um medidor de energia Modbus TCP (porta 5020), com registradores de entrada, holding e coils | Profile `sample-power-meter` e testes da fonte de íons |
| `ethernetip-sim` | Um CLP CompactLogix com algumas tags (velocidade de motor, contador, setpoint...) | Profiles `compactlogix-plc` e `eip-mytest` |
| `ascii-sim` | Um instrumento de texto que responde a comandos como `MEAS:TEMP?` e `SET:SP 25` | Profile `ascii-instrument` |

Eles existem só para teste e nunca vão para os gateways. O uso está em [AMBIENTE-DEV.md](AMBIENTE-DEV.md).
