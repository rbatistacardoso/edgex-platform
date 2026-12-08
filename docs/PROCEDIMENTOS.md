# Como alterar a coleta de um gateway em produção?

Comece no `edgex-fleet-config`. Abra o `devices.yaml` do site, procure o equipamento pelo nome e siga o campo `profileName` até seu perfil. No exemplo da linha de embalagem, o site é `sites/plant-a/area-packaging/ipc-01/`, o equipamento é `Pkg-CompactLogix-01` e o perfil fica em `profiles/pkg-compactlogix-01.yaml` dentro do site. O gateway já pede o comando de leitura `PlcTelemetry` a cada cinco segundos.

## A variável já aparece no perfil. Como começar a coletá-la?

1. Procure a variável em `deviceResources`. Se ela já estiver nas `resourceOperations` de `PlcTelemetry`, já faz parte da coleta. Consulte a resposta do comando ou acompanhe o evento no broker antes de editar.
2. Se quiser incluí-la no mesmo evento das outras medidas, acrescente `- deviceResource: NomeDoRecurso` às operações de `PlcTelemetry`. Use o nome exato do recurso. Todos os equipamentos que usam esse perfil passam a receber o campo quando executam esse comando.
3. Se apenas um equipamento precisar da medida, ou se ela precisar de outro intervalo, acrescente ao `autoEvents` desse equipamento uma entrada como `{ sourceName: NomeDoRecurso, interval: "30s", onChange: false }`. Isso produz um evento separado. A frota exige fontes de agendamento somente de leitura.

## A variável existe no CLP. Como acrescentá-la ao perfil?

Suponha que o programa do CLP tenha uma tag `Motor_Temperature` do tipo `REAL`, em graus Celsius. Confirme o nome, o tipo e a unidade no controlador. Nesse exemplo, o driver EtherNet/IP já consegue ler o valor. Acrescente esta entrada em `deviceResources` no perfil de produção:

```yaml
  - name: MotorTemperature
    description: Temperatura do motor
    isHidden: false
    attributes:
      tagName: Motor_Temperature
    properties:
      valueType: Float32
      readWrite: R
      units: "°C"
```

Agora você pode pedir `MotorTemperature` pelo nome. Para recebê-la junto da velocidade, inclua `- deviceResource: MotorTemperature` em `PlcTelemetry`. O intervalo que já existe no cadastro continua valendo. [Como o perfil descreve uma medida](PROFILES.md)

## O driver ainda não sabe ler o valor. Onde mudar?

Por exemplo, o [driver CompactLogix](../device-services/device-ethernetip/) aceita `Int32`, mas uma tag de 64 bits exigiria suporte a outro tipo. Mudar o tipo declarado no YAML não ensina o driver a decodificar a resposta.

1. No `edgex-platform`, implemente a leitura no driver, teste o novo tipo e exercite o caso com um simulador ou equipamento de teste. Se introduzir um atributo no perfil, inclua a verificação correspondente no [validador](../config-sync/validate.go). [Ambiente de desenvolvimento](AMBIENTE-DEV.md)
2. [Publique uma versão](VERSOES.md) que contenha a mudança. Confira como a sua revisão da frota seleciona as imagens. Na revisão que usa `scripts/deploy.sh` com versões fixadas em `compose.yaml`, atualize ali a referência à imagem publicada. Na organização por versão da plataforma, importe o pacote e ajuste `stack_version` conforme o guia de publicação.
3. Descreva a variável no perfil de produção e inclua-a na coleta desejada. Aplique a configuração junto com a versão que entende o novo tipo.

## Como conferir e enviar a mudança?

Na máquina de desenvolvimento, abra a raiz do `edgex-fleet-config`. Para os gateways gerenciados pelo script de deploy, primeiro prepare uma cópia local do que seria enviado:

```bash
scripts/deploy.sh --render-only plant-a/area-packaging/ipc-01
```

O script verifica a configuração da frota e monta `.rendered/plant-a/area-packaging/ipc-01/` sem acessar o gateway. Abra o perfil e o `devices.yaml` nessa pasta e confira se o nome do recurso, o comando e o agendamento combinam. O pacote reflete os arquivos da cópia local em que você executou o script.

Para aplicar a mudança, execute na mesma cópia, com acesso SSH ao gateway:

```bash
scripts/deploy.sh plant-a/area-packaging/ipc-01
```

O argumento seleciona o destino em `gateways.txt`. O script copia o pacote para `/opt/edgex`, aplica o Compose e executa novamente o [sync](CONFIGURACAO.md). Depois de o cadastro ser aceito, peça a leitura **no gateway**:

```bash
curl -sS http://127.0.0.1:59882/api/v3/device/name/Pkg-CompactLogix-01/PlcTelemetry
```

Procure `MotorTemperature` e seu valor na resposta. Se você agendou o recurso separadamente, use o nome dele no fim da URL. Para confirmar também a coleta automática, acompanhe o tópico do equipamento no broker da planta e procure a leitura no evento recebido. [Como acompanhar a entrega](DIAGNOSTICO.md)

[Início da wiki](README.md)
