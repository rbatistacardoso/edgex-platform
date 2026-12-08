# Como escrever o perfil de um instrumento quando o EdgeX não diz o que deu errado?

Quando um perfil está errado, o EdgeX mostra só o sintoma. Ele diz "timeout" ou "a regex não casou", mas não diz por quê. O motivo está nos bytes que passaram pelo cabo. Talvez o instrumento termine as respostas com CR em vez de CRLF. Talvez ele mande uma saudação assim que alguém conecta, e daí em diante cada resposta chega atrasada em uma pergunta. Quem escreve perfis à mão resolve isso olhando o tráfego e comparando com o manual.

O **profile-lab** faz esse trabalho com dois agentes de IA. O **executor** escreve o perfil e o testa pelo mesmo código do driver que roda no gateway. Ele enxerga só o que o EdgeX enxerga. O **supervisor** enxerga cada byte da conversa entre o driver e o instrumento, descobre o que o instrumento realmente faz e ensina o executor a corrigir o perfil. No fim, o supervisor entrega um relatório dizendo o que foi corrigido e o que nenhum perfil consegue resolver.

## Quem enxerga o quê

```mermaid
flowchart LR
    E[Executor<br/>escreve e testa o perfil] -- device_read --> D[Driver ASCII real]
    D --> T[Proxy espião]
    T --> I[Instrumento ou simulador]
    T -. cada byte, nos dois sentidos .-> L[(Registro do fio)]
    L -- wire_log --> S[Supervisor<br/>lê o fio e o manual]
    S -- wire_probe --> I
    S -- orientações --> E
```

O executor não vê o fio de propósito. Assim, os testes dele são honestos: se o perfil só funciona porque alguém olhou o tráfego e ajustou a regex por tentativa, o problema continua escondido. O supervisor não edita o perfil. Ele explica a causa, mostra a evidência e diz o que mudar. Essa divisão não depende só das instruções dos agentes. Cada agente recebe apenas as ferramentas do seu papel.

O proxy espião fica no caminho entre o driver e o instrumento. O driver conecta no proxy, o proxy conecta no instrumento e repassa tudo. No caminho, ele anota cada pedaço de dado com horário e sentido, mostrando caracteres invisíveis como `\r` e `\n`. Antes de cada ação do executor, o laboratório escreve uma nota no registro, para que o supervisor saiba quais bytes pertencem a qual leitura.

## Um exemplo: o TC-200

O simulador tem um instrumento fictício, o controlador de temperatura TC-200, feito para ensaiar as pegadinhas mais comuns. O [manual dele](../device-services/device-ascii-stream/profile-lab/examples/tc200-manual.md) diz que os comandos terminam com CR e lista os comandos. O manual não conta duas coisas, como muitos manuais reais. O TC-200 manda `TC-200 READY` assim que alguém conecta, e a cada 30 segundos manda um alarme `!ALM T1 HIGH` sem ninguém pedir.

Veja o que acontece com a saudação. O driver conecta, pede `T1?` e lê a primeira linha que chega, que é `TC-200 READY`. O EdgeX informa que a resposta não casou com a regex. A resposta verdadeira a `T1?` fica esperando no buffer e vai ser lida como resposta da próxima pergunta. A partir daí, cada leitura recebe a resposta da pergunta anterior.

```mermaid
sequenceDiagram
    participant D as Driver
    participant I as TC-200
    I->>D: TC-200 READY\r (ninguém pediu)
    D->>I: T1?\r
    Note over D: lê "TC-200 READY" como resposta de T1?
    I->>D: T1 +023.4 C\r (fica no buffer)
    D->>I: T2?\r
    Note over D: lê "T1 +023.4 C" como resposta de T2?
```

Pelo EdgeX, isso parece uma regex errada no primeiro recurso e valores trocados depois. No registro do fio, a causa aparece na primeira linha. O supervisor também conclui que nenhum perfil resolve isso, porque o driver não tem como descartar uma saudação. Essa conclusão vai para o relatório como **lacuna do driver**, com a sugestão do recurso que faltaria no driver.

## Como o supervisor classifica o que encontra

| Classificação | Exemplo | Quem resolve |
|---|---|---|
| Correção do perfil | A regex espera `T1=23.4`, mas o instrumento responde `T1 +023.4 C` | Executor, no perfil |
| Configuração do equipamento | O instrumento termina com CR e o cadastro diz CRLF | `Terminator` no cadastro do equipamento |
| Estado do instrumento | O sensor 2 está desconectado e responde `T2 SENSOR_OPEN` | O perfil aceita o texto, com tipo `String` |
| Lacuna do driver | Saudação ao conectar, alarmes espontâneos, resposta em duas linhas | Uma mudança no driver |

O trabalho termina quando cada recurso pedido é lido pelo menos três vezes seguidas sem erro, o fio mostra que cada resposta pertence à pergunta que a pediu e nenhum byte fica sem explicação. Se só restarem lacunas do driver, o supervisor para e explica.

## Experimente com o simulador

Você precisa de Go e do Claude Code instalado (`claude`). Na raiz do repositório, abra dois terminais. No primeiro, ligue o TC-200:

```bash
make lab-sim
```

O simulador escuta em `127.0.0.1:9101`. No segundo terminal, abra o laboratório:

```bash
make lab
```

O Claude Code abre com o supervisor no comando. Ele começa conferindo a sessão, lê o manual, escuta o que o instrumento manda sozinho e então chama o executor. Você acompanha a conversa e pode interromper para dar orientações, como faria com um colega. O perfil fica em `.profile-lab/tc200.yaml`. Cada sessão ganha uma pasta em `.profile-lab/runs/`, com o registro completo do fio (`wire.jsonl`) e o relatório final (`report.md`).

Para rodar sem interação e só acompanhar o andamento, peça o modo `--headless`:

```bash
make lab LAB_EXTRA=--headless
```

## Use com um instrumento real

Troque o endereço, o arquivo do perfil e o manual:

```bash
make lab LAB_INSTRUMENT=192.168.10.50:4001 LAB_PROFILE=dev/profiles/novo.yaml LAB_MANUAL=notas-do-instrumento.md LAB_FLAGS=
```

`LAB_FLAGS=` vazio deixa a sondagem direta e as escritas desligadas. Isso importa porque, num instrumento real, um comando enviado só para "ver o que acontece" pode ligar alta tensão ou um aquecedor. Para deixar o supervisor perguntar ao instrumento, libere só comandos que você sabe que apenas leem. Por exemplo, `--probe-allow '^(P[1-5]|PZ)$'` libera as leituras de pressão do MKS 937A. Use `--allow-writes` só quando o objetivo incluir escrita.

O laboratório usa o código do driver diretamente, sem subir o EdgeX. Por isso, as transformações de valor do EdgeX (escala, offset, máscara) não são aplicadas nos testes.

## Só quero ver o tráfego

Para olhar o fio sem agentes, use o proxy espião sozinho. Ele mostra cada pedaço de dado no terminal enquanto o EdgeX ou outro programa conversa com o instrumento:

```bash
cd device-services/device-ascii-stream
go run ./profile-lab tap --upstream 192.168.10.50:4001 --listen 0.0.0.0:19001
```

Depois, aponte o `Host` e a `Port` do equipamento no cadastro para o computador onde o proxy está, na porta 19001.

A referência técnica, em inglês, está no [README do profile-lab](../device-services/device-ascii-stream/profile-lab/README.md).

[Início da wiki](README.md)
