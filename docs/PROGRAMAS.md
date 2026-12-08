# Qual programa faz a leitura e quem recebe o resultado?

Quando você pede uma medida, quem conversa com o instrumento é o *device service*, o driver daquele equipamento. Depois que o driver publica uma leitura no barramento interno do EdgeX, outros programas podem recebê-la. O serviço de dados (`core-data`) e os exportadores são consumidores desse barramento. Assim, o programa que envia uma pressão para o broker da planta pode trabalhar com a leitura sem precisar conhecer o comando `P1`.

## Quem conversa com o equipamento?

**Instrumentos de texto.** O `device-ascii-stream` envia comandos por TCP, diretamente ao instrumento ou por um conversor serial–Ethernet. Ele usa o [perfil](PROFILES.md) para montar cada pedido e interpretar a resposta. Mantém uma conexão por equipamento e faz uma pergunta por vez em cada conexão. Imagine que uma resposta do canal 1 chega depois do prazo, quando o driver já quer ler o canal 2. Para evitar atribuir aquela pressão ao canal errado, o driver fecha a conexão ao expirar o prazo. Antes de cada comando, ele também confere se a conexão está em silêncio e viva: descarta texto que chegou sem ter sido pedido e troca a conexão que o instrumento fechou. Enquanto está desconectado, tenta reconectar em segundo plano a cada cinco segundos. Uma escrita que falhou não é repetida automaticamente. [Acompanhe uma troca de mensagens no driver ASCII](../device-services/device-ascii-stream/COMO-FUNCIONA.md).

**Controladores CompactLogix.** Uma *tag* é uma variável identificada por nome no programa do CLP. O [driver EtherNet/IP](../device-services/device-ethernetip/) lê ou escreve essa variável usando o nome e o tipo descritos no perfil. Ele aceita `Bool`, `Int16`, `Int32` e `Float32`. No cadastro você indica o endereço do CLP. Os padrões são porta 44818, slot 0 para a CPU e prazo de três segundos. O driver abre a conexão ao receber o primeiro pedido e a reaproveita. Um erro de comunicação fecha a conexão e o pedido seguinte abre outra. Pedidos dirigidos ao mesmo CLP esperam sua vez, enquanto CLPs diferentes podem ser atendidos em paralelo.

**Equipamentos Modbus TCP.** A plataforma usa o driver oficial `device-modbus` para acessar registradores e bits, como os usados pela fonte de íons. Para experimentar sem a fonte, o [simulador Modbus](../simulators/modbus-sim/) atende na porta 5020. O [perfil do medidor](../dev/profiles/sample-power-meter.yaml) mostra como indicar o endereço de cada valor.

Nos três casos, o driver encontra seus equipamentos no cadastro do EdgeX. A ferramenta que preenche esse cadastro roda uma vez e termina. Veja [o que o sync faz antes da primeira leitura](CONFIGURACAO.md).

## Para onde vai a leitura?

O `app-mqtt-export` recebe eventos pelo barramento e os publica no broker MQTT configurado para o gateway. Uma aplicação pode assinar um tópico nesse broker para acompanhar um equipamento. O [teste local](AMBIENTE-DEV.md) usa um segundo broker para você observar a entrega.

Quando o destino é PostgreSQL ou TimescaleDB, o `app-timescale-export` pode gravar uma linha por leitura. A configuração `InsertSQL` contém a instrução de gravação e `Columns` indica qual campo ocupa cada posição, como hora, equipamento e valor. Ao iniciar, o programa verifica se reconhece esses campos e se a quantidade corresponde aos parâmetros do SQL. Você pode filtrar equipamentos e recursos. As leituras selecionadas de um evento são gravadas juntas em uma transação.

Se o banco estiver indisponível, o exportador pode guardar o evento no gateway para tentar entregá-lo mais tarde. Essa função do EdgeX se chama *store-and-forward*. O intervalo e o limite de tentativas vêm da configuração. Se a função estiver desativada, a falha de gravação perde o evento. Veja a [referência do exportador](../app-services/app-timescale-export/README.md) para os campos aceitos e um exemplo de tabela.

[Início da wiki](README.md) · [Diagnosticar uma leitura](DIAGNOSTICO.md)
