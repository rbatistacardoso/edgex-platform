# Como o perfil do MKS 937A representa a pressão?

Procure `Channel1Pressure` no [perfil do MKS 937A](../../../dev/profiles/mks-937a.yaml). Quando uma aplicação pede essa medida, o driver envia `P1`, com retorno de carro (`CR`) no fim da linha. O controlador pode responder com um número em notação científica ou com uma condição do canal, como `NOGAUGE!`. Guardar a resposta como texto permite distinguir uma pressão baixa de uma entrada sem sensor.

## De onde veio o comando?

O laboratório já usava um IOC, o programa que controlava o instrumento pelo EPICS. No [protocolo StreamDevice](mks937a.proto), a operação `pressure` monta a pergunta com a letra P e o número do canal. O mesmo arquivo mostra como o IOC tratava respostas de estado e confirmações de ajustes. Os registros de [medição](mks937a.db), [relés](mks937aRelays.db), [controle](mks937aControls.db) e [proteção](mks937aProtection.db) mostram onde essas operações eram usadas.

Para conferir a especificação do fabricante, consulte o *HPS Series 937A Multi-Sensor System — Operation and Maintenance Manual* e o *937A RS-232/RS-485 Serial Communication Manual*. Os PDFs são referências locais. O driver em execução usa o perfil e o cadastro do equipamento.

[Entender o perfil e a validação das escritas](../../PROFILES.md) · [Cadastrar um controlador no gateway](../../CONFIGURACAO.md) · [Início da wiki](../../README.md)
