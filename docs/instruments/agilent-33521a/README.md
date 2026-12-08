# Como o EdgeX conversa com o Keysight 33521A?

O 33521A é um gerador de funções e formas de onda arbitrárias de um canal, até 30 MHz. O driver abre uma conexão diretamente com o instrumento na porta TCP 5025, termina cada linha com `LF` e aguarda a resposta por um segundo. Para transferir formas de onda longas, pode ser necessário aumentar `TimeoutMs` no cadastro.

O [perfil do 33521A](../../../dev/profiles/agilent-33521a.yaml) descreve 53 recursos com os nomes usados no [IOC EPICS](https://gitlab.cnpem.br/aro/device-iocs/agilent33521a-epics-ioc). O comando `AllReadbacks` reúne 24 leituras em um pedido ao EdgeX. As escritas acrescentam `;*OPC?` para que o instrumento confirme o fim da operação com `1`, como no [gerador SML01](../rs-sml01/README.md).

O driver mantém a sessão reservada e envia `:SYST:ERR?` após receber `1`. O código zero conclui a escrita. Outro código aparece na mensagem de erro junto com a descrição do instrumento. Essa consulta consome a entrada mais antiga da fila, que também pode ter sido gerada por um comando anterior. Para conferir o valor efetivamente aplicado, consulte o recurso de leitura correspondente ao ajuste.

## Como o perfil trata o valor de um ajuste?

No protocolo SCPI, um ponto e vírgula separa dois comandos na mesma linha. Por isso o perfil confere a entrada antes de montar o texto que o instrumento vai receber.

- Para escolher a função da onda, use uma das opções `SIN`, `SQU`, `TRI`, `RAMP`, `PULS`, `PRBS`, `NOIS`, `ARB` ou `DC`. O espaçamento da varredura aceita `LIN` ou `LOG`. As sequências pseudoaleatórias disponíveis são `PN7`, `PN9`, `PN11`, `PN15`, `PN20` e `PN23`.
- Para carregar um arquivo, o perfil põe o caminho entre aspas. Ele permite barras invertidas no caminho e rejeita aspas e caracteres de controle na entrada. Para enviar os próprios pontos a `ArbitraryLoadWfmData-Cmd`, use um nome seguido dos valores separados por vírgula, como `minhaOnda,0.1,-0.5,1`. O campo rejeita ponto e vírgula.
- Para limpar a memória, `ClearMemory-Cmd` exige `true`. Os limites numéricos dos ajustes vêm dos campos `DRVL` e `DRVH` do IOC. Frequência e carga podem restringir ainda mais o que o gerador aceita, como o limite de ±5 V em 50 Ω.

## De onde vêm os comandos e as unidades?

O [protocolo StreamDevice](agilent33521a.proto) mostra os comandos e os [registros do IOC](agilent33521a.db) mostram como os operadores os utilizavam. A referência do fabricante é o *Keysight 33500 Series Waveform Generator — Operating and Service Guide*, consultado localmente.

Dois detalhes ajudam a comparar os arquivos. O perfil usa `bps` tanto para ajustar quanto para ler `PRBSBitRate`, corrigindo a unidade `s` do ajuste no IOC. O IOC também usa um campo chamado `INP` para enviar `ArbitraryLoadWfmData-Cmd`. No perfil, essa operação é uma escrita. Os registros `Save-Cmd` e `SaveTrg` cuidavam da persistência interna do IOC e ficaram fora da interface do instrumento.

[Entender o perfil e a validação das escritas](../../PROFILES.md) · [Início da wiki](../../README.md)
