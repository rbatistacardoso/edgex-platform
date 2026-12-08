# Como funciona o device-ascii-stream

Explicação do driver em linguagem simples, sem depender de conhecer o código. Para a referência técnica (configuração e atributos do profile), veja o [README](README.md).

## A ideia geral

Muitos instrumentos de laboratório, como o medidor de vácuo MKS 937A, conversam por texto simples: você manda uma linha como `P1` e ele responde com outra, como `1.20E-05`. Este driver é o "tradutor" entre o EdgeX e esse tipo de instrumento.

O código não sabe nada de nenhum instrumento específico. Quem diz o que fazer é o **profile** (o arquivo YAML). Para cada dado que você quer ler, ele informa duas coisas:
- **qual texto enviar** (`readCommand`, por exemplo `P1`);
- **como recortar o valor da resposta** (`readRegex`, um padrão de texto que diz "pegue esta parte").

Para suportar um instrumento novo, basta escrever um profile novo, sem mudar o código.

## Passo a passo de uma leitura

```mermaid
sequenceDiagram
    autonumber
    participant E as EdgeX
    participant D as Driver
    participant I as Instrumento

    E->>D: Do equipamento X, quero os valores A, B e C
    D->>D: Confere a configuração (endereço, porta, fim de linha, tempo limite)
    D->>D: Monta a lista: qual comando e qual padrão para cada valor
    D->>D: Pega a conexão do equipamento X
    Note over D: Espera a vez: uma conversa por equipamento de cada vez
    alt Desconectado e a última tentativa falhou há menos de 5 s
        D-->>E: Erro: equipamento desconectado
    else Desconectado
        D->>I: Liga de novo
    end
    loop Para cada valor pedido
        alt Este comando já foi enviado neste pedido
            D->>D: Reaproveita a resposta
        else
            D->>I: P1 + fim de linha
            alt A resposta chega a tempo
                I-->>D: 1.20E-05
            else A resposta não chega a tempo
                D->>I: Desliga a conexão
                D-->>E: Erro: sem resposta (o próximo pedido liga de novo)
            end
        end
        D->>D: Recorta o valor com o padrão e converte para o tipo certo
    end
    Note over D: Libera a vez
    D-->>E: Todos os valores (ou o erro do primeiro que falhou)
```

1. **O EdgeX pede os dados.** Pode ser um agendamento ("leia a pressão a cada 5 segundos") ou alguém consultando pela API. O pedido diz: "do equipamento X, quero os valores A, B e C".

2. **O driver confere a configuração.** Endereço IP, porta, qual delimitador marca o fim de mensagem (como quebra de linha ou `;FF` no modo `SEMICOLON_FF`) e quanto tempo esperar pela resposta. Se algo estiver errado, ele já devolve um erro.

3. **O driver prepara a lista de tarefas.** Para cada valor pedido, anota qual comando enviar e qual padrão usar para recortar a resposta.

4. **O driver pega a conexão daquele equipamento.** Cada equipamento tem uma conexão TCP própria que fica aberta o tempo todo, como uma ligação telefônica que não se desliga entre uma pergunta e outra. Se alguém mudou o endereço do equipamento, a conexão antiga é encerrada e uma nova é aberta.

5. **Espera a vez.** Uma leitura agendada e uma escrita para o mesmo instrumento compartilham a sessão. O driver atende um pedido de cada vez. O prazo `RequestTimeoutMs` inclui a espera na fila, a conexão e todas as trocas do lote. Quando esse prazo vence na fila, o driver devolve erro antes de enviar o comando. Cada troca também tem seu próprio limite, `TimeoutMs`.

6. **Confere se está conectado.** Se a conexão caiu e a última tentativa de reconectar falhou há menos de 5 segundos, o driver desiste na hora e devolve "equipamento desconectado". Sem isso, cada leitura agendada ficaria esperando o tempo máximo toda vez, e o sistema ficaria lento sem motivo. Se a conexão caiu mas não houve falha recente, ele simplesmente liga de novo.

7. **A conversa em si.** Para cada valor pedido:
   - **Se o mesmo comando já foi enviado neste mesmo pedido**, a resposta é reaproveitada. Alguns instrumentos devolvem várias informações numa única resposta (todos os canais de uma vez, por exemplo). Se cinco valores vêm da mesma resposta, o comando vai uma vez só e cada valor recorta o seu pedaço.
   - Envia o comando (`P1` + delimitador configurado) e espera **uma** mensagem terminada de volta, até o tempo limite (com teto de tamanho para proteger a memória).
   - **Se a resposta não chega a tempo**, o driver desliga a conexão e devolve um erro. A pergunta não é repetida. O próximo pedido liga de novo (veja "A conexão", abaixo, para entender por quê).
   - Aplica o padrão para recortar o valor (`1.20E-05`).
   - Converte para o tipo certo: número, texto ou verdadeiro/falso.

8. **Libera a vez** e devolve ao EdgeX todos os valores. Se algum passo falhou, devolve um erro dizendo qual valor deu problema.

## A escrita

```mermaid
sequenceDiagram
    participant E as EdgeX
    participant D as Driver
    participant I as Instrumento

    E->>D: Escreva 5 no valor R
    D->>D: Monta o comando a partir do modelo ("SET {value}" vira "SET 5")
    D->>D: Recusa se tiver CR, LF ou o delimitador
    Note over D: Espera a vez
    D->>I: SET 5 + delimitador
    I-->>D: Uma resposta terminada (sempre lida)
    opt A resposta é provisória
        I-->>D: Confirmação final na mesma conexão
    end
    opt O perfil define a resposta esperada
        D->>D: Confere se a resposta bate, senão é erro
    end
    opt O perfil pede verificação
        D->>I: Consulta de verificação
        I-->>D: Estado ou código de erro
    end
    D-->>E: Resultado da escrita
```

É parecida com a leitura, com três cuidados a mais:
- O comando é **montado** a partir de um modelo. Por exemplo, `SET {value}` vira `SET 5` quando você escreve 5.
- Se o valor ou comando montado contiver CR, LF ou o delimitador configurado (como `;FF`), o driver **recusa**. Do contrário, alguém poderia esconder um segundo comando dentro do valor.
- O driver **nunca reenvia** uma escrita sozinho. Se ele mandou "ligar relé" e a resposta não veio, não dá para saber se o instrumento recebeu. Repetir às cegas pode ser perigoso, então essa decisão fica com quem pediu.

O perfil do MKS 937A identifica `PENDING` como resposta provisória e exige `OK` para concluir a escrita. Nos geradores SCPI, o driver recebe `1` de `*OPC?` e consulta a fila de erros na mesma sessão. Se um ajuste do lote falhar, a mensagem identifica o recurso, quantas escritas terminaram e quantas ficaram por executar.

## A conexão

```mermaid
stateDiagram-v2
    [*] --> Desconectado: equipamento cadastrado
    Desconectado --> Desconectado: falhou, tenta de novo em 5 s
    Desconectado --> Conectado: conseguiu conectar
    Conectado --> Desconectado: resposta não veio no tempo (o driver desliga)
    Conectado --> Desconectado: conexão quebrou
```

Para cada equipamento, uma tarefa fica rodando em segundo plano. Enquanto a conexão está caída, ela tenta reconectar a cada 5 segundos. Quando a conexão está de pé, ela fica parada, só esperando ser avisada se cair.

A decisão mais importante está aqui: **se a resposta não chega a tempo, o driver desliga e liga de novo**.

Por quê? Imagine que o driver pergunta a pressão do canal 1 e a resposta demora. Ele desiste de esperar e, logo em seguida, pergunta a pressão do canal 2. Aí chega a resposta atrasada do canal 1. Se a conexão continuasse a mesma, o driver acharia que aquela é a resposta do canal 2. Como a resposta não diz de qual canal é (é só um número, como `1.2E-05`), o canal 2 passaria a mostrar a pressão do canal 1, sem nenhum erro. E o atraso se arrastaria: cada pergunta seguinte receberia a resposta da anterior. Isso é inadmissível.

Desligando, a resposta atrasada chega numa conexão que não existe mais e se perde. A conversa seguinte começa numa conexão nova e limpa. O custo é pequeno: religar leva milissegundos e só acontece quando uma resposta atrasa.

A conexão também é fechada e reaberta quando quebra: o instrumento desligou, a rede caiu ou não foi possível enviar.

Um cuidado que fica: quando o instrumento está ligado por um conversor serial→rede, o conversor pode guardar a resposta atrasada do lado serial e entregá-la na conexão nova. Isso depende do modelo do conversor.
