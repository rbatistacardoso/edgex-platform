# Como o EdgeX conversa com o gerador R&S SML01?

O SML01 gera sinais de radiofrequência de 9 kHz a 1,1 GHz. Ele recebe comandos pela porta serial. No laboratório, um conversor serial–Ethernet permite que o driver abra uma conexão TCP com o conversor e envie comandos ao gerador. A interface serial usa 9600 baud, oito bits de dados, sem paridade e um bit de parada (8N1). No cadastro do gateway, configure o endereço do conversor, o fim de linha `CRLF` e o prazo de dois segundos para a resposta.

## Como saber que um ajuste terminou?

Um comando de ajuste SCPI normalmente deixa o gerador em silêncio. Como o driver aguarda uma linha de resposta, o [perfil do SML01](../../../dev/profiles/rs-sml01.yaml) acrescenta `;*OPC?` ao ajuste. Essa pergunta pede ao instrumento que confirme o fim da operação. Quando chega a resposta `1`, o driver pode consultar a fila de erros.

O perfil cobre os 14 recursos usados pelo [IOC EPICS do SML01](https://gitlab.cnpem.br/aro/device-iocs/sml01-epics-ioc). Os nomes correspondem às variáveis do IOC. Os sufixos `-SP`, `-Sel` e `-Cmd` identificam escritas. `-RB`, `-Sts` e `-Cte` identificam leituras. Para acompanhar as leituras em conjunto, agende o comando `AllReadbacks`.

O driver mantém a sessão reservada e envia `:SYST:ERR?` após receber `1`. O código zero conclui a escrita. Outro código aparece na mensagem de erro junto com a descrição do instrumento. Essa consulta consome a entrada mais antiga da fila, que também pode ter sido gerada por um comando anterior. Para conferir o valor efetivamente aplicado, consulte o recurso de leitura correspondente ao ajuste.

## O que conferir ao migrar do IOC?

- O IOC desativava a modulação AM e o controle automático de nível (ALC) ao iniciar. O perfil deixa esses ajustes a cargo de um pedido explícito. Para pedir um reset, `Reset-Cmd` exige `true`.
- O nome histórico `OutputEnbl` corresponde a `:POW:ALC:STAT`, que controla o ALC. Quem precisa atuar na saída de RF deve distinguir essa operação de `:OUTP:STAT`.
- `Frequency` usa `:SOUR:FREQ` e representa a frequência da portadora de RF. A descrição antiga do IOC falava em AM.
- O registro `RFLvl-SP` do IOC menciona um registro ausente, `PwrAmplitude-RB`. O perfil do EdgeX independe dessa ligação. Ele identifica a potência como dBm, então confira a unidade no painel se alguém tiver alterado `:UNIT:POWer`.

O [protocolo](sml01.proto) mostra as mensagens enviadas e os [registros EPICS](sml01.db) dão contexto aos nomes. A referência do fabricante é o *R&S SML01/SML02/SML03, SMV03 Signal Generator — Operating Manual*, consultado localmente.

[Entender o perfil e a validação das escritas](../../PROFILES.md) · [Início da wiki](../../README.md)
