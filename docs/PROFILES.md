# Como um perfil ensina o driver a ler uma medida?

Abra o [perfil do MKS 937A](../dev/profiles/mks-937a.yaml) e procure por `Channel1Pressure`. Esse é o nome que uma aplicação usa para pedir a pressão do canal 1. Na mesma entrada, `readCommand` contém `P1`, o texto que o controlador espera receber. Já `readRegex` indica o trecho da resposta que o driver deve devolver. É por isso que um único driver de texto consegue atender instrumentos com comandos diferentes.

## O que entra no perfil?

Cada entrada em `deviceResources` descreve uma medida ou um ajuste. Dê um nome ao recurso, declare seu tipo e indique se ele permite leitura (`R`), escrita (`W`) ou ambas (`RW`). Escolha o tipo de acordo com as respostas reais. O canal do MKS pode devolver tanto uma pressão quanto um estado como `HV_OFF!`. Descrevê-lo como texto permite receber os dois.

Os atributos dependem de como o equipamento se comunica.

| Se você precisa acessar… | O que o driver procura no perfil |
|---|---|
| Um registrador ou bit Modbus | `primaryTable` escolhe a tabela (entradas, holding registers, coils ou entradas discretas). `startingAddress` indica a posição a partir de zero. Veja o [medidor de energia](../dev/profiles/sample-power-meter.yaml). |
| Uma variável de um CLP CompactLogix | `tagName` identifica a variável pelo nome usado no CLP. Declare o mesmo tipo que o programa do controlador usa. Veja o [CLP simulado](../dev/profiles/compactlogix-plc.yaml). |
| Uma medida ou ajuste por texto | Para ler, indique `readCommand` e, se quiser recortar parte da resposta, `readRegex` (opcional). Para escrever, use `writeTemplate` com `{value}`, um template do Go (`{{...}}`) ou um comando fixo como `HWRESET`. Use `writeAckRegex` para identificar a confirmação final. O perfil também pode indicar uma resposta provisória com `writePendingRegex` ou conferir o ajuste com `writeVerifyCommand` e `writeVerifyRegex`. Veja o [instrumento ASCII de teste](../dev/profiles/ascii-instrument.yaml). |

Quando vários recursos fazem sentido juntos, você pode reuni-los em um comando em `deviceCommands`. A aplicação faz um único pedido ao EdgeX. O driver ainda pode precisar de várias trocas com o instrumento. Para agendar esse pedido, use um comando de leitura. Ao definir limites ou conversões numéricas, escreva números YAML, como `30` em `maximum`. Com aspas, o campo passa a ser texto e o EdgeX pode recusar o perfil.

### Formatos aceitos em `writeTemplate`

O simulador ASCII usa um modelo simples, como `SET:SP {value}`. Já os perfis do MKS 937A, SML01 e 33521A também usam expressões de template do Go (`{{...}}`) para formatar ajustes ou comandos fixos sem valor (como `HWRESET`). Quando o instrumento tem endereço (como o MKS 937B num fio RS-485), o perfil escreve `{address}` no lugar do número e cada device informa o seu em `Address`, junto do IP e da porta. Assim um único perfil serve para todos os aparelhos do mesmo modelo (veja [como funciona](../device-services/device-ascii-stream/COMO-FUNCIONA.md#o-endereço-do-instrumento)).

Tanto o [driver](../device-services/device-ascii-stream/internal/driver/driver.go) quanto o [validador](../config-sync/validate.go) aceitam esses três formatos e conferem a sintaxe dos templates do Go durante a validação.

## Como preparar um perfil novo?

1. Escolha uma operação que você conhece no equipamento. Confira no manual o pedido, o fim de linha e as respostas possíveis. Se já existir um IOC, o programa que comandava o instrumento pelo EPICS, compare os comandos que ele realmente usava. Veja as referências do [MKS 937A](instruments/mks-937a/README.md), do [MKS 937B](instruments/mks-937b/README.md), do [SML01](instruments/rs-sml01/README.md) e do [33521A](instruments/agilent-33521a/README.md).
2. Descreva o recurso no perfil e associe um equipamento de teste a ele no [cadastro](CONFIGURACAO.md). Rode a validação para encontrar referências ou atributos incorretos. Depois confira a comunicação com o instrumento ou com um simulador que implemente aquele protocolo.
3. Guarde exemplos reutilizáveis em [dev/profiles](../dev/profiles/). Lá também ficam os perfis que o [ambiente local](AMBIENTE-DEV.md) usa nos testes. Para produção, adapte o perfil no repositório da frota. As tags de um CLP real, por exemplo, dependem do programa instalado naquele controlador.

[Início da wiki](README.md)
