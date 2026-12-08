# A leitura parou de chegar. Onde procurar?

Imagine que o painel deixou de mostrar a temperatura do equipamento `ASCII-Instrument-01`. O painel sozinho não diz se o instrumento parou de responder ou se uma leitura válida ficou pelo caminho. Os testes abaixo permitem observar três pontos distintos: o cadastro, uma leitura feita na hora e a entrega de um evento ao broker.

Os nomes, portas e tópicos dos exemplos vêm do [ambiente de desenvolvimento](AMBIENTE-DEV.md). Execute os comandos na raiz do repositório e substitua esses valores pelos do seu gateway ao investigar outro ambiente.

## O gateway conhece o equipamento?

Confira primeiro se os serviços subiram, incluindo os que já terminaram.

```bash
docker compose -f stack/compose.yaml -f dev/compose.override.yaml --env-file dev/dev.env --profile local-broker ps -a
docker logs edgex-config-sync
```

O resultado esperado para o `edgex-config-sync` é `Exited (0)`. Ele termina assim que conclui o [cadastro](CONFIGURACAO.md). Se o código for diferente de zero, procure no log o perfil recusado ou o serviço que ele estava esperando. Em seguida, consulte o nome exato do equipamento no cadastro.

```bash
curl -s http://127.0.0.1:59881/api/v3/device/name/ASCII-Instrument-01
```

Se o equipamento não aparecer, confira o nome no [arquivo de dispositivos](../dev/devices.yaml) e o resultado do sync. Se aparecer, veja `adminState` e `operatingState`. O estado administrativo `LOCKED` bloqueia o acesso. O esperado para operar é `UNLOCKED`. O estado operacional `DOWN` indica que o EdgeX considera o equipamento indisponível. Mesmo com `UP`, vale testar a comunicação.

## O instrumento responde a um pedido feito agora?

Peça a leitura ao serviço de comandos do EdgeX. Ele vai encaminhá-la ao driver, que tentará conversar com o instrumento.

```bash
curl -s http://127.0.0.1:59882/api/v3/device/name/ASCII-Instrument-01/InstrumentTelemetry
```

Se vier um valor, você confirmou a comunicação naquele momento. Passe à entrega das leituras agendadas abaixo. Se vier um erro ou apenas `Request timeout`, leia o log do driver. O serviço de comandos pode esgotar seu próprio prazo antes que o erro detalhado chegue à aplicação.

```bash
docker logs --since 5m edgex-device-ascii-stream 2>&1 | grep -Ei 'error|warn'
```

Para os outros drivers, use `edgex-device-ethernetip` ou `edgex-device-modbus`. A mensagem `AutoEvent - error occurs when reading resource` identifica uma falha na coleta agendada. O trecho seguinte ajuda a escolher o teste de rede.

| Trecho do erro | O que verificar |
|---|---|
| `lookup` seguido de `no such host` ou `i/o timeout` | A falha ocorreu ao resolver o nome. Confira o host no cadastro e se o simulador está na rede do serviço. |
| `connection refused` | A conexão foi recusada. Confira a porta e se o instrumento ou conversor aceita conexões nela. |
| `i/o timeout` | O prazo terminou. Veja no restante da mensagem se o driver ainda tentava conectar ou se já aguardava a resposta ao comando. |
| `no route to host` | Confira se a rede do container tem rota até o endereço do instrumento e se a VLAN é a esperada. |

Para testar a partir da rede do driver, abra uma conexão TCP com o simulador usando um container temporário.

```bash
docker run --rm --network container:edgex-device-ascii-stream busybox nc -zv -w 3 ascii-sim 9001
```

Uma conexão bem-sucedida confirma que a porta aceita conexões. A leitura pelo EdgeX verifica também o protocolo e a resposta. Se a conexão falhar, compare com um teste na máquina hospedeira (`nc -zv <ip> <porta>`, usando um endereço acessível dali). Uma diferença entre os resultados ajuda a localizar o problema no caminho de rede do Docker.

## A leitura agendada chega ao destino?

Confira no cadastro se há um `autoEvents` para a medida e qual é o intervalo. No ambiente local, os comandos abaixo aguardam uma mensagem, primeiro no barramento interno e depois no broker que representa a planta. Procure pelo equipamento em questão no tópico. Se houver vários publicando, restrinja a assinatura ao tópico desejado. Ajuste o prazo de 15 segundos ao intervalo da coleta.

```bash
docker exec edgex-mqtt-broker mosquitto_sub -t 'edgex/events/#' -v -C 1 -W 15
docker exec external-mqtt-broker mosquitto_sub -t 'lab-dev/#' -v -C 1 -W 15
```

Se o evento aparece internamente e falta no destino, confira o endereço configurado para o broker e os registros do exportador com `docker logs --since 5m edgex-app-mqtt-export`. Com `make up-remote`, faça a segunda assinatura no broker remoto. O endereço usado pelo exportador precisa funcionar de dentro do container.

## O que muda conforme o driver?

**Instrumentos ASCII.** Procure por `connect failed` ou `not connected (reconnecting every 5s)`. O driver tenta restabelecer a conexão em segundo plano. Se o instrumento demorar além do prazo para responder, o driver fecha a conexão para evitar entregar a resposta atrasada ao pedido seguinte. Um aviso `discarded N unexpected bytes` mostra um texto que o instrumento enviou sem ter sido perguntado, como uma linha a mais numa resposta, um eco ou uma mensagem de boas-vindas. O driver jogou o texto fora antes de enviar o comando seguinte, para que ele não fosse tomado como resposta, mas o aviso repetido indica que o perfil não descreve tudo o que o instrumento responde. Se aparecer `regex ... no match`, a resposta chegou: compare o texto recebido com o formato do perfil. Um erro como `parse ... as Float32` pode indicar que o instrumento devolveu um estado, como `LO`, onde o perfil exigia um número. Numa escrita, `write ack mismatch` indica uma confirmação diferente da esperada. Veja [como o driver trata as respostas](../device-services/device-ascii-stream/COMO-FUNCIONA.md).

**CLPs CompactLogix.** O driver tenta conectar quando recebe um pedido. Com o CLP fora da rede, veja o erro da leitura agendada e o prazo `TimeoutMs` do cadastro. Depois de um erro de comunicação, o próximo pedido tenta abrir outra conexão. Em `read tag`, confira a existência, o nome e o tipo da variável no programa do CLP. Em `invalid CIP slot`, confira o slot da CPU (normalmente 0 no CompactLogix). Em `unsupported EtherNet/IP valueType`, compare o perfil com os [tipos aceitos](PROGRAMAS.md).

**Equipamentos Modbus.** Se a porta responder mas a leitura falhar, confira no cadastro o `UnitID`, que identifica a unidade à qual o pedido se destina. Confira também a unidade de tempo: o campo `Timeout` do Modbus está em segundos. Os outros dois drivers usam `TimeoutMs`, em milissegundos.

## Como verificar se o conversor serial entrega uma resposta antiga após a reconexão?

Use o conversor de bancada em modo TCP transparente e ligue sua porta serial a um adaptador USB–serial no computador Linux. O teste executa o driver no computador e usa o adaptador para representar o instrumento. Ajuste a velocidade, a paridade e a interface aos dois lados do enlace. O exemplo usa 9600 baud e 8N1. Substitua o endereço e a porta pelos do conversor de bancada.

```bash
cd device-services/device-ascii-stream
export ASCII_BENCH_TTY=/dev/ttyUSB0
export ASCII_BENCH_ENDPOINT=192.0.2.10:4001
stty -F "$ASCII_BENCH_TTY" raw -echo 9600 cs8 -parenb -cstopb -crtscts
go test -v -count=1 ./internal/driver -run '^TestBenchSerialConverterLateReply$'
```

O driver pede `P1` e espera 500 ms. O instrumento simulado responde `1` depois de 750 ms, enquanto o driver já tenta ler `P2` em outra conexão. O teste passa quando `P1` vence e `P2` recebe `2`. Se `P2` receber `1`, o conversor encaminhou a resposta do pedido anterior. Nesse caso, valide o comportamento de descarte ou ressincronização oferecido pelo modelo antes de usar a reconexão para retomar a coleta. Registre modelo, firmware, configuração e resultado. Um erro de comunicação serial ou um segundo timeout deixa o ensaio inconclusivo.

## Como perceber quando um equipamento fica indisponível?

O SDK dos drivers pode marcar um equipamento como `DOWN` depois de falhas consecutivas e voltar a testá-lo após um intervalo. Isso permite alertar pelo estado do cadastro. Confira a configuração efetiva antes de usar `UP` como sinal de comunicação. Com o acompanhamento desativado, um instrumento desconectado pode continuar aparecendo como disponível.

```bash
docker run --rm --network container:edgex-device-ethernetip busybox \
  wget -qO- http://edgex-device-ethernetip:59902/api/v3/config | grep -oE '"(AllowedFails|DeviceDownTimeout)":[0-9]+'
```

Por exemplo, na seção `Device`, `AllowedFails: 3` estabelece três falhas consecutivas antes de marcar o equipamento como indisponível e `DeviceDownTimeout: 30` dá um intervalo de 30 segundos para a nova tentativa. A configuração do projeto deixa esses campos no padrão do SDK. Com `AllowedFails` igual a zero, esse acompanhamento está desligado.

[Início da wiki](README.md)
