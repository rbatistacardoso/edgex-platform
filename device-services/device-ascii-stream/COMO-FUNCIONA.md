# Como funciona o device-ascii-stream

Explicação do driver em linguagem simples, sem depender de conhecer o código. Para a referência técnica (configuração e atributos do profile), veja o [README](README.md).

## A ideia geral

Muitos instrumentos de laboratório, como o medidor de vácuo MKS 937A, conversam por texto simples: você manda uma linha como `P1` e ele responde com outra, como `1.20E-05`. Este driver é o "tradutor" entre o EdgeX e esse tipo de instrumento.

O código não sabe nada de nenhum instrumento específico. Quem diz o que fazer é o **profile** (o arquivo YAML). Para cada dado que você quer ler, ele informa duas coisas:
- **qual texto enviar** (`readCommand`, por exemplo `P1`);
- **como recortar o valor da resposta** (`readRegex`, um padrão de texto que diz "pegue esta parte").

Para suportar um instrumento novo, basta escrever um profile novo, sem mudar o código.

## O endereço do instrumento

Alguns instrumentos dividem o mesmo fio com outros (RS-485) e só respondem quando a mensagem começa com o endereço deles. O MKS 937B é assim: `@002PRZ?` é "aparelho 002, me dê as pressões", e ele responde `@002ACK...`.

O endereço não é do modelo, é de cada aparelho, como o IP e a porta. Por isso ele fica no **device**, e o **profile** só marca onde ele entra, com `{address}`:

```mermaid
flowchart LR
    P["Profile (um por modelo)<br/>readCommand: @{address}PRZ?"] --> D["Driver troca<br/>{address} pelo Address"]
    V["Device (um por aparelho)<br/>Address: 002"] --> D
    D --> W["Enviado: @002PRZ?"]
```

- O mesmo profile serve para todos os 937B; cada device diz o seu número.
- O padrão da resposta também usa `{address}`, então uma resposta de outro aparelho não é aceita.
- Se o profile pede `{address}` e o device não tem `Address`, o driver recusa o pedido **antes de enviar qualquer coisa**: mandar um comando sem endereço num fio compartilhado poderia confundir outro aparelho.
- O endereço só aceita letras, números, `.`, `_` e `-`, para que ninguém consiga enfiar um segundo comando por ele.
- Instrumentos sem endereço (RS-232 ponto a ponto, ou só TCP) simplesmente não usam `{address}`.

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
            D->>D: Olha a conexão antes de enviar (veja "Antes de cada envio")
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
   - Antes de enviar, olha rapidamente a conexão: joga fora qualquer texto que chegou sem ter sido pedido e, se o instrumento tiver desligado a conexão, abre uma nova. Os detalhes estão em "Antes de cada envio", abaixo.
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

Um cuidado que fica: quando o instrumento está ligado por um conversor serial→rede, o conversor pode guardar a resposta atrasada do lado serial e entregá-la na conexão nova. Se ela chegar antes do próximo comando, a checagem descrita abaixo a descarta. Se chegar depois, o driver não tem como distingui-la da resposta certa. Isso depende do modelo do conversor.

## Antes de cada envio

As respostas não dizem a qual pergunta pertencem. O driver casa pergunta e resposta pela ordem: a próxima linha que chega é a resposta do comando que acabou de sair. Isso só dá certo se, no instante do envio, a conexão estiver **em silêncio** e **viva**. Por isso, antes de cada comando, o driver dá uma olhada rápida na conexão, de cerca de 1 milissegundo, sem esperar por nada.

```mermaid
flowchart TD
    A[Vai enviar um comando] --> B{O que tem na conexão?}
    B -->|Nada| E[Envia o comando]
    B -->|Texto que ninguém pediu| C[Registra um aviso no log e joga o texto fora]
    C --> E
    B -->|O instrumento ou a rede fechou a conexão| D[Abre uma conexão nova]
    D --> F{A nova conexão está boa?}
    F -->|Sim| E
    F -->|Não| G[Erro: comando não enviado]
```

**Texto que ninguém pediu.** Imagine um medidor que responde ao `P1` com duas linhas, `1.20E-05` e `9.99E-01`, quando o perfil espera uma só. O driver lê a primeira como resposta do `P1`, e a segunda fica parada na conexão. Sem a checagem, essa sobra viraria a resposta do `P2`, a do `P2` viraria a do `P3`, e assim por diante: todos os canais mostrariam valores trocados, sem nenhum erro. Com a checagem, a sobra é descartada antes do `P2` sair, e o log ganha um aviso `discarded N unexpected bytes` com o texto descartado. Esse aviso é sinal de que o perfil não descreve tudo o que o instrumento envia. O mesmo vale para eco de comandos e mensagens de boas-vindas.

Descartar a sobra é seguro porque ela chegou antes de o comando sair: não pode ser a resposta dele. O driver descarta em vez de reconectar porque alguns equipamentos mandam uma mensagem de boas-vindas a cada conexão nova, e reconectar faria isso se repetir sem fim.

**Conexão fechada pelo outro lado.** Quando o instrumento reinicia, ele fecha a conexão, mas o driver só percebe quando usa a conexão de novo. Antes, o primeiro pedido depois do reinício falhava com "resultado desconhecido". Agora a checagem percebe o fechamento antes do envio e abre uma conexão nova na hora. Isso vale também para escritas, porque nada foi enviado ainda: não há risco de executar o comando duas vezes. Se a conexão nova também não servir, o pedido falha com "comando não enviado".

**Instrumento que não para de falar.** Se chegarem mais de 64 KiB sem ninguém pedir, o driver desiste de limpar, fecha a conexão e abre outra, para não ficar preso descartando texto.

**O que a checagem não resolve.** Ela olha a conexão só no instante do envio. Uma linha extra que chega **depois** de o próximo comando sair ainda seria tomada como resposta dele. O mesmo acontece com uma mensagem de boas-vindas que chega logo depois de uma conexão nova, junto com o primeiro comando. A checagem diminui muito a chance do problema, mas o remédio definitivo é o perfil descrever exatamente o que o instrumento responde.
