# Como o perfil do MKS 937A representa a pressão?

Procure `Channel1Pressure` no [perfil do MKS 937A](../../../dev/profiles/mks-937a.yaml). Quando uma aplicação pede essa medida, o driver envia `P1`, com retorno de carro (`CR`) no fim da linha. O controlador pode responder com um número em notação científica ou com uma condição do canal, como `NOGAUGE!`. Guardar a resposta como texto permite distinguir uma pressão baixa de uma entrada sem sensor.

## Quando a escrita termina?

Para os comandos de alimentação do cátodo e do filamento, o perfil espera `OK`. Se o controlador responder `PENDING`, o driver mantém a conexão reservada até receber a confirmação final. `AGAIN` retorna erro ao solicitante. Se o prazo vencer após `PENDING`, o ajuste fica com resultado indeterminado e o driver encerra a conexão.

Na bancada, registre a revisão do controlador e observe a sequência durante uma operação já prevista pelo operador. O protocolo EPICS registra um caminho com `PENDING` seguido de `OK` para o cátodo frio. O manual orienta confirmar o estado após 500 ms. Se a revisão instalada exigir uma consulta de estado, identifique no manual o comando e o estado que comprovam a operação antes de habilitar essa escrita. [Manual de comunicação do 937A, tabelas 7 e 8](https://www.mks.com/mam/celum/celum_assets/resources/937A-RS232-RS485-MAN.pdf#page=26)

## De onde veio o comando?

O laboratório já usava um IOC, o programa que controlava o instrumento pelo EPICS. No [protocolo StreamDevice](mks937a.proto), a operação `pressure` monta a pergunta com a letra P e o número do canal. O mesmo arquivo mostra como o IOC tratava respostas de estado e confirmações de ajustes. Os registros de [medição](mks937a.db), [relés](mks937aRelays.db), [controle](mks937aControls.db) e [proteção](mks937aProtection.db) mostram onde essas operações eram usadas.

Para conferir a especificação do fabricante, consulte o *HPS Series 937A Multi-Sensor System — Operation and Maintenance Manual* e o *937A RS-232/RS-485 Serial Communication Manual*. Os PDFs são referências locais. O driver em execução usa o perfil e o cadastro do equipamento.

[Entender o perfil e a validação das escritas](../../PROFILES.md) · [Cadastrar um controlador no gateway](../../CONFIGURACAO.md) · [Início da wiki](../../README.md)
