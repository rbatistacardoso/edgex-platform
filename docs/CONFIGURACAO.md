# Como o EdgeX fica sabendo que um equipamento existe?

Imagine que você instalou dois controladores MKS 937A no laboratório. Os dois entendem o comando `P1` para ler a pressão do canal 1. Mas, para pedir a leitura da bancada certa, o gateway precisa saber onde cada controlador está. A ferramenta `edgex-config-sync` reúne essas informações e as registra no `core-metadata`, o serviço do EdgeX que guarda o cadastro dos equipamentos.

## O que você descreve nos arquivos?

O **perfil** descreve o modelo. No [perfil do MKS 937A](../dev/profiles/mks-937a.yaml), o recurso `Channel1Pressure` diz ao driver que envie `P1` e indica que parte da resposta devolver ao EdgeX. Os dois controladores podem usar o mesmo perfil.

O **devices.yaml** descreve os exemplares instalados naquele gateway. Você poderia chamar um deles de `vacuo-bancada-1` e o outro de `vacuo-bancada-2`. Para cada um, informe o endereço e a porta, o nome do perfil e o serviço responsável pela comunicação, neste caso `device-ascii-stream`. Se quiser leituras periódicas, indique também o que ler e com que frequência em `autoEvents`. O [cadastro de desenvolvimento](../dev/devices.yaml) mostra um arquivo completo para os simuladores.

A frota fornece os arquivos de produção. A ferramenta procura os perfis nas subpastas de `PROFILES_DIR` e abre o cadastro indicado por `DEVICES_FILE`.

## O que acontece quando o sync roda?

1. **Confere os arquivos.** Se o cadastro mencionar um perfil inexistente ou agendar uma leitura que o perfil não conhece, o programa aponta o erro e para antes de alterar o EdgeX. O comando `edgex-config-sync validate` permite fazer essa mesma conferência offline. Assim dá para detectar o problema antes do deploy.
2. **Registra os perfis necessários.** Depois que o `core-metadata` responde, o programa envia os perfis mencionados na lista de equipamentos daquele gateway. Se um deles já estiver cadastrado, atualiza sua definição.
3. **Espera pelos drivers.** Para as duas bancadas, por exemplo, o programa espera que o serviço `device-ascii-stream` esteja pronto para receber equipamentos. Não basta o driver constar no cadastro, porque esse registro fica guardado de uma execução para outra. O programa pergunta ao próprio driver se ele está no ar (`/api/v3/ping`). Se o driver estava reiniciando, o programa espera ainda que ele se apresente de novo ao `core-metadata`, o que só acontece depois de carregar os perfis. Sem essa espera, um equipamento cadastrado cedo demais derrubava o driver, e o Docker precisava reiniciá-lo. Se a espera exceder o prazo da execução (120 segundos por padrão), o log indica qual serviço a ferramenta estava aguardando e o que faltou.
4. **Aplica o cadastro e termina.** Para cada nome do arquivo, cria um registro se ele estiver faltando ou atualiza o registro existente. Em ambos os casos acrescenta a etiqueta `fleet-managed`, inclusive quando aquele nome já havia sido cadastrado à mão. Se um registro com essa etiqueta saiu da lista, o programa o remove. Uma lista inteiramente vazia exige uma escolha explícita, `ALLOW_EMPTY_DEVICE_LIST=true`, para evitar apagar o cadastro da frota por engano.

## E se o instrumento mudar de endereço?

Você corrige o endereço de `vacuo-bancada-1` no arquivo da frota. Na próxima execução, o `sync` encontra o registro pelo nome e aplica o endereço novo. A tarefa dele termina aí. Quando chegar o próximo pedido de pressão, **o driver** abre a conexão com o controlador e envia `P1`. Por isso, uma sincronização bem-sucedida confirma que o EdgeX aceitou o cadastro. Para verificar se o instrumento responde, faça uma [leitura de teste](DIAGNOSTICO.md).

Hoje o programa reaplica os registros existentes a cada execução, inclusive quando os campos já coincidem. Isso reinicia seus agendamentos de leitura. O comportamento está documentado na [decisão sobre configuração](adr/ADR-002-config-sync-owns-the-contract.md), e a sequência pode ser acompanhada na função `runSync` da [implementação](../config-sync/main.go).

[Início da wiki](README.md) · [Como escrever um perfil](PROFILES.md)
