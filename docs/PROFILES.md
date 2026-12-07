# Profiles

Esta página explica o que é um profile, o que cada programa de comunicação espera encontrar nele e para que serve o catálogo deste repositório. Volte à [página inicial](README.md) para os outros assuntos.

## O que é

Um profile é o "dicionário" de um tipo de equipamento. Os programas de comunicação são genéricos: o mesmo programa conversa com qualquer CLP ou qualquer instrumento de texto. Quem diz "este equipamento tem um valor chamado `Pressure1`, e é assim que se lê" é o profile.

```mermaid
flowchart LR
    P["Profile: os valores e onde cada um fica"] --> DS["Programa de comunicação genérico"]
    D["Cadastro do equipamento: endereço e qual profile usa"] --> DS
    DS --> EQ["Equipamento"]
```

Um profile tem duas partes:
- **Valores** (`deviceResources`): cada um com nome, tipo (número, verdadeiro/falso, texto), se pode ser lido e/ou escrito, e os **atributos**, que dizem ao programa onde o valor fica.
- **Comandos** (`deviceCommands`, opcionais): grupos de valores lidos juntos, numa única pergunta ao equipamento.

## O que cada programa espera nos atributos

Os atributos são a parte que muda de um tipo de comunicação para outro:

| Programa | Atributos de cada valor | Exemplo |
|---|---|---|
| `device-modbus` | Tabela (`primaryTable`: registradores de entrada, holding, coils ou entradas discretas) e número do registrador (`startingAddress`, contado a partir de 0) | Registrador de entrada 0 |
| `device-ethernetip` | Nome da tag no CLP (`tagName`) | `LEBT_FC_CLOSED` |
| `device-ascii-stream` | Texto enviado para ler (`readCommand`) e como recortar a resposta (`readRegex`); para escrever, o modelo do comando (`writeTemplate`) e, opcionalmente, como reconhecer a confirmação (`writeAckRegex`) | Envia `P1`, recorta o número da resposta |

Alguns cuidados que valem para todos:
- **Números sem aspas.** Campos como `minimum`, `maximum` e `scale` têm que ser números (`30`), não texto (`"30"`). Com aspas, o EdgeX recusa o profile inteiro.
- **Leitura ou escrita.** Cada valor diz se pode ser lido (`R`), escrito (`W`) ou os dois (`RW`). Na frota, um valor que escreve nunca pode ser lido automaticamente; essa regra é conferida no `edgex-fleet-config`.
- **Tipo certo.** O tipo do valor no profile tem que ser o mesmo do equipamento. Um número inteiro descrito como número com vírgula, por exemplo, não é lido.

## O catálogo deste repositório

A pasta `config-sync/profiles/` guarda dois tipos de profile:

```mermaid
flowchart TD
    C["config-sync/profiles/"] --> OEM["Catálogo de instrumentos (OEM): MKS 937A, R&S SML01, Keysight 33521A, instrumento ASCII genérico, medidor de energia Modbus"]
    C --> SIMP["Profiles dos simuladores: CLP de teste, tag única de teste"]
    OEM -. "ponto de partida" .-> FL["edgex-fleet-config: profiles de produção"]
    SIMP --> DEV["Ambiente de desenvolvimento e teste de ponta a ponta"]
```

- O **catálogo de instrumentos** é um modelo para quem for usar os nossos programas com aquele instrumento. Ninguém é obrigado a usá-lo como está.
- Os **profiles dos simuladores** combinam com os simuladores deste repositório e servem ao ambiente de desenvolvimento.
- **Nenhum deles vai para produção diretamente.** Os profiles de produção vivem no `edgex-fleet-config`, copiados daqui quando útil e livres para mudar. Profiles de CLP, que descrevem o programa de um CLP específico, existem só lá.

## Escrevendo um profile para um instrumento novo

1. Junte o material de referência: manual de comunicação do fabricante e, se existir, o IOC EPICS que já conversava com o instrumento. Ele mostra quais comandos eram usados e como as respostas eram lidas. Guarde em `docs/instruments/<instrumento>/` (manuais em PDF ficam só na sua máquina, fora do git).
2. Escreva um valor para cada medida ou ajuste que interessa, com os atributos do programa certo.
3. Teste contra o instrumento real, ou contra um simulador, no ambiente de desenvolvimento.
4. Coloque no catálogo (`config-sync/profiles/`) se servir para outras pessoas, e no `edgex-fleet-config` para produção.

O exemplo completo de como isso foi feito para o MKS 937A está em [instruments/mks-937a](instruments/mks-937a/README.md).
