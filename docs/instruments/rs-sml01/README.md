# R&S SML01: material de referência

Arquivos usados uma única vez para escrever o profile [`rs-sml01.yaml`](../../../config-sync/profiles/rs-sml01.yaml). O driver não lê nada daqui.

O SML01 é um gerador de sinais de RF (9 kHz a 1,1 GHz) da Rohde & Schwarz. Ele fala pela porta serial; um conversor serial↔Ethernet (9600 baud, 8N1) deixa o EdgeX conversar com ele por TCP.

- `sml01.proto` e `sml01.db`: protocolo StreamDevice e banco de dados do IOC EPICS [`sml01-epics-ioc`](https://gitlab.cnpem.br/aro/device-iocs/sml01-epics-ioc). O profile tem **só os comandos que o IOC usa** (14 valores, um por record, com o mesmo nome do PV). Não é o conjunto completo de comandos do instrumento.
- Manual do fabricante (não fica no git; guarde uma cópia local nesta pasta se quiser): *R&S SML01/SML02/SML03, SMV03 Signal Generator — Operating Manual*. Todos os comandos do IOC foram conferidos nele.

## Como o profile conversa com o gerador

- Cada linha termina com CR LF e o gerador tem 2 segundos para responder, como no IOC.
- Os comandos de ajuste do SCPI não têm resposta, mas o nosso programa sempre espera uma linha de volta. Por isso cada escrita termina com `;*OPC?`: o gerador executa o ajuste e responde `1` quando terminou. É a mesma técnica que o próprio manual mostra.
- Os ajustes (`-SP`, `-Sel`, `-Cmd`) só escrevem; as leituras (`-RB`, `-Sts`, `-Cte`) só leem. O comando `AllReadbacks` lê tudo de uma vez e pode ser usado em leituras automáticas.

## O que ficou diferente do IOC, de propósito

- Ao iniciar, o IOC desligava a modulação AM e o ALC (`@init`). O EdgeX nunca escreve no instrumento por conta própria, então isso não foi copiado.
- `Reset-Cmd` só age quando recebe `true`; `false` é recusado em vez de resetar o gerador.

## Problemas encontrados no IOC (mantidos no profile para os nomes baterem)

- **`OutputEnbl` não liga a saída de RF.** O comando é `:POW:ALC:STAT`, que liga o controle automático de nível (ALC). A saída de RF seria `:OUTP:STAT`.
- **`Frequency` é a frequência da portadora de RF** (`:SOUR:FREQ`), embora o IOC a descreva como "frequência de AM".
- **`RFLvl-SP` aponta (`FLNK`) para um record que não existe** (`PwrAmplitude-RB`). Não afeta o profile.
- As potências são lidas em dBm. Se alguém mudar a unidade no painel (`:UNIT:POWer`), as respostas mudam de unidade e o profile continua chamando de dBm.
