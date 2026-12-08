# Como o gateway lê um instrumento?

Imagine que você quer saber a pressão no canal 1 de um controlador MKS 937A. Para o operador, basta identificar o controlador e pedir a pressão. Para o equipamento, o pedido precisa chegar pela conexão certa, escrito no formato que ele entende. É no gateway que o EdgeX faz essa tradução.

## Da pergunta à resposta

1. Uma aplicação pede a leitura de `Channel1Pressure` pelo nome do equipamento. O serviço de comandos do EdgeX (`core-command`) encaminha o pedido ao programa responsável por aquele equipamento.
2. Esse programa, chamado *device service* ou driver, usa o endereço do cadastro para encontrar o instrumento. No [perfil do MKS 937A](../dev/profiles/mks-937a.yaml), ele encontra o texto que deve enviar para ler o canal 1, `P1`, e a regra para interpretar a resposta.
3. O controlador pode responder com uma pressão, como `1.2E-05`, ou com um estado, como `NOGAUGE!`. O perfil preserva a resposta como texto para que a aplicação também consiga mostrar quando não há sensor.

O gateway também pode coletar dados em intervalos definidos no cadastro. Nesse caso o driver publica as leituras no **barramento interno**, por onde os programas do EdgeX trocam mensagens. O exportador MQTT recebe o evento e o envia ao broker da planta, o servidor ao qual outras aplicações se conectam para receber os dados. Veja [quem participa da coleta e da entrega](PROGRAMAS.md).

## De onde vêm os programas e os endereços?

Neste repositório, o [arquivo Compose](../stack/compose.yaml) descreve os serviços que o gateway pode executar e como eles se conectam. Alguns já vêm do EdgeX, como o cadastro de equipamentos, o serviço de comandos e o driver Modbus. Aqui também mantemos os drivers para instrumentos de texto e CLPs CompactLogix. Cada gateway ativa os drivers usados pelos seus equipamentos.

Quem instala a plataforma é o repositório `edgex-fleet-config`. Ele escolhe uma versão publicada, fornece os perfis de produção e descreve os instrumentos de cada gateway. Dois laboratórios podem usar a mesma versão e ter controladores em endereços diferentes. A [ferramenta de configuração](CONFIGURACAO.md) lê esses arquivos no gateway e registra os instrumentos no EdgeX.

Para experimentar esse caminho, siga o [guia de desenvolvimento](AMBIENTE-DEV.md). Se a mudança precisar chegar à frota, veja [como publicar uma versão](VERSOES.md).

[Início da wiki](README.md)
