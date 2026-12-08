# Como experimentar o gateway sem instrumentos reais?

Você pode pedir uma medida ao EdgeX no seu computador e receber a resposta de um simulador. O teste usa o mesmo [Compose dos gateways](../stack/compose.yaml). Uma [configuração adicional](../dev/compose.override.yaml) constrói os programas a partir do código local e liga três simuladores. O primeiro responde como um medidor Modbus, o segundo como um CLP CompactLogix e o terceiro como um instrumento que recebe comandos de texto.

## Ligue o ambiente e acompanhe uma leitura

Na raiz do repositório, execute os comandos abaixo em sequência. Os testes unitários usam Go. Para subir os serviços, você precisa do Docker com Compose. O teste de ponta a ponta também usa Bash, curl e Python 3.

```bash
make test
make up
make smoke
```

O primeiro comando testa os programas isoladamente. O segundo inicia o gateway local. O [roteiro executado por make smoke](../scripts/smoke_test.sh) espera o [sync](CONFIGURACAO.md) terminar, procura os três equipamentos no cadastro e pede leituras e escritas a cada um. Por exemplo, ele muda o ajuste do instrumento ASCII para `42.5` e lê o valor de volta. Por fim, espera uma mensagem de cada simulador no broker que faz o papel da planta. Se uma etapa falhar, comece o [diagnóstico](DIAGNOSTICO.md) por ela.

Para ver quais equipamentos e leituras estão agendados, abra o [devices.yaml de desenvolvimento](../dev/devices.yaml). Você também pode acompanhar os serviços com `make logs` ou abrir a interface do EdgeX em `http://localhost:4000`.

## Onde observar as mensagens MQTT?

Com `make up`, o broker interno do EdgeX fica acessível no seu computador pela porta 1884. A porta 1883 leva ao segundo broker, chamado `external-mqtt-broker`. Uma mensagem recebida ali já passou pelo exportador. Para esperar a próxima entrega por até 15 segundos, use:

```bash
docker exec external-mqtt-broker mosquitto_sub -t 'lab-dev/#' -v -C 1 -W 15
```

Para testar com o broker do laboratório, use o comando abaixo no lugar de `make up`. Substitua o endereço por um que o container consiga alcançar. Dentro dele, `localhost` aponta para o próprio container.

```bash
make up-remote MQTT_EXPORT_BROKER=tcp://broker.exemplo.com:1883
```

Nesse modo, o teste automático pula a verificação no broker externo local. Confira a entrega no broker escolhido, nos tópicos abaixo de `lab-dev/bench-01/gw-01/`.

## Quando desligar e quando testar com a frota?

Ao terminar, ou antes de trocar o modo do broker, execute `make down`. Ele remove os containers e os volumes do ambiente, inclusive o banco local.

O simulador ASCII também pode imitar o TC-200, um controlador de temperatura fictício com as manias de instrumentos reais. Com `ASCII_PERSONA=tc200`, ele termina as mensagens com CR, manda uma saudação ao conectar (`ASCII_BANNER`, ligada por padrão) e um alarme espontâneo periódico (`ASCII_ALARM_EVERY`, 30 s por padrão, `0` desliga). O [laboratório de perfis](LABORATORIO-PROFILES.md) usa esse modo com `make lab-sim`.

Use este ambiente para testar código com os [simuladores](../simulators/). Para exercitar o cadastro de um site ou o exportador opcional para TimescaleDB, use o ambiente do `edgex-fleet-config`, com acesso aos equipamentos ou ao banco de teste correspondente. Os dois ambientes usam os mesmos nomes de containers, então desligue um antes de iniciar o outro.

[Início da wiki](README.md)
