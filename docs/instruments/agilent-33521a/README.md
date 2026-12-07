# Keysight (Agilent) 33521A: material de referência

Arquivos usados uma única vez para escrever o profile [`agilent-33521a.yaml`](../../../config-sync/profiles/agilent-33521a.yaml). O driver não lê nada daqui.

O 33521A é um gerador de funções e formas de onda arbitrárias de um canal, até 30 MHz. Ele fala direto pela rede (porta TCP 5025).

- `agilent33521a.proto` e `agilent33521a.db`: protocolo StreamDevice e banco de dados do IOC EPICS [`agilent33521a-epics-ioc`](https://gitlab.cnpem.br/aro/device-iocs/agilent33521a-epics-ioc). O profile tem **só os comandos que o IOC usa** (53 valores, um por record, com o mesmo nome do PV). Ficaram de fora `Save-Cmd` e `SaveTrg`, que são do autosave do IOC e não falam com o instrumento.
- Manual do fabricante (não fica no git; guarde uma cópia local nesta pasta se quiser): *Keysight 33500 Series Waveform Generator — Operating and Service Guide*. Todos os comandos do IOC foram conferidos nele.

## Como o profile conversa com o gerador

- Cada linha termina com LF e o gerador tem 1 segundo para responder, como no IOC. Aumente o `TimeoutMs` se for enviar formas de onda longas.
- Cada escrita termina com `;*OPC?`, e o gerador responde `1` quando terminou (o mesmo motivo explicado no [SML01](../rs-sml01/README.md)).
- Os limites mínimo e máximo de cada ajuste numérico são os do IOC (`DRVL`/`DRVH`). O instrumento pode ser mais restritivo conforme a frequência e a carga (por exemplo, ±5 V em 50 Ω).
- `AllReadbacks` lê as 24 leituras de uma vez e pode ser usado em leituras automáticas.

## Proteção contra comandos "encaixados"

No SCPI, `;` separa comandos numa mesma linha. Sem cuidado, alguém poderia escrever `SIN;*RST` num campo de texto e resetar o gerador. O profile confere o texto antes de enviar:

- **Escolhas** (`WfmFunction-Sel`, `SweepSpacing-Sel`, `PRBSSeqType-Sel`) só aceitam as opções do IOC, na forma curta do SCPI: `SIN`, `SQU`, `TRI`, `RAMP`, `PULS`, `PRBS`, `NOIS`, `ARB`, `DC`; `LIN`, `LOG`; `PN7` a `PN23`.
- **Nomes de arquivo** vão entre aspas e não podem conter aspas nem caracteres de controle. Caminhos com `\` (como `INT:\BUILTIN\EXP_RISE.ARB`) funcionam.
- **Dados de forma de onda** (`ArbitraryLoadWfmData-Cmd`) são o nome seguido dos pontos separados por vírgula, por exemplo `minhaOnda,0.1,-0.5,1`, e não podem conter `;`.
- `ClearMemory-Cmd` só age com `true`.

Um valor recusado faz a escrita falhar antes de qualquer coisa chegar ao instrumento.

## Problemas encontrados no IOC

- **`PRBSBitRate-SP` tem unidade `s`**; o certo é `bps` (a leitura `-RB` já usa `bps`). O profile usa `bps` nos dois.
- **`ArbitraryLoadWfmData-Cmd` usa o campo `INP`** num record que só envia dados. Funciona no IOC, mas é estranho. Não afeta o profile.
