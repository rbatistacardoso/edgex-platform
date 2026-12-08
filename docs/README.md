# Wiki do edgex-platform

Como uma leitura de pressão sai de um instrumento e chega a uma aplicação? No laboratório, um computador chamado **gateway** conversa com os equipamentos pela rede. Nele roda o EdgeX, um conjunto de programas que faz as leituras e as entrega a outros sistemas. Esta wiki acompanha esse caminho e mostra como experimentá-lo no seu computador.

## Conheça o gateway a partir de uma leitura

1. [Siga uma leitura de pressão](VISAO-GERAL.md) para entender o que acontece entre o pedido de uma aplicação e a resposta do instrumento.
2. [Abra o perfil do equipamento](PROFILES.md) para descobrir como o nome de uma medida se transforma em um comando que o instrumento entende.
3. [Veja como o gateway recebe seu cadastro](CONFIGURACAO.md). É aqui que um modelo de instrumento ganha nome, endereço e um driver responsável por atendê-lo.
4. [Acompanhe os programas em execução](PROGRAMAS.md) para entender quem conversa com o instrumento e quem leva a leitura até um broker MQTT ou banco de dados.

## Trabalhe com a plataforma

- [Altere a coleta de um gateway](PROCEDIMENTOS.md) para acrescentar uma variável, preparar o pacote na sua máquina e conferir a leitura em produção.
- [Experimente com simuladores](AMBIENTE-DEV.md) para ler e escrever sem precisar de um equipamento de bancada.
- [Escreva o perfil de um instrumento novo com ajuda de agentes de IA](LABORATORIO-PROFILES.md). Um agente testa o perfil enquanto outro observa o tráfego do instrumento e explica o que o EdgeX não consegue ver.
- [Investigue uma leitura que parou de chegar](DIAGNOSTICO.md) para descobrir se ela parou no cadastro, na comunicação ou na entrega.
- [Publique uma versão](VERSOES.md) para que a frota possa instalar a mudança nos gateways. As [decisões de arquitetura](adr/README.md) explicam por que a versão inclui os programas e a configuração que os faz funcionar juntos.

Para adaptar um perfil, consulte os exemplos dos controladores de vácuo [MKS 937A](instruments/mks-937a/README.md) e [MKS 937B](instruments/mks-937b/README.md), do [gerador de sinais R&S SML01](instruments/rs-sml01/README.md) e do [gerador de formas de onda Keysight 33521A](instruments/agilent-33521a/README.md). Para navegar pelo código a partir da raiz, use o [README do repositório](../README.md).
