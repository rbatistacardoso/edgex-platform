# Controlador de vácuo MKS 937B

Este guia explica como o perfil [dev/profiles/mks-937b.yaml](../../../dev/profiles/mks-937b.yaml) lê um controlador MKS 937B com o driver `device-ascii-stream`. O perfil foi testado em 2026-12-08 num 937B real, em produção, e **só lê**: ele não tem nenhum comando de escrita.

## Protocolo e enquadramento

O 937B fala o protocolo nativo da série 900. Toda mensagem começa com o endereço do aparelho e termina com os três caracteres `;FF`:

- pergunta: `@002PRZ?;FF` ("aparelho 002, me dê as pressões");
- resposta: `@002ACK3.40E-08 NOGAUGE 7.60E-07 NOGAUGE NO_GAUGE LO<E-03;FF`;
- recusa: `@002NAK:COMB_DISABLED;FF` (texto ou código, conforme o modo `SEM` do aparelho).

Diferente do [MKS 937A](../mks-937a/README.md), que usa `\r`, o 937B precisa de `Terminator: "SEMICOLON_FF"` no device. O driver acrescenta `;FF` ao enviar e o retira da resposta antes de aplicar o `readRegex`.

## Endereço: no device, não no perfil

O endereço (`001` a `253`, padrão de fábrica `253`) é de cada aparelho, como o IP e a porta. O perfil escreve `{address}` em todo comando e padrão, e cada device informa o seu:

```yaml
protocols:
  ascii-tcp:
    Host: "10.0.4.169"
    Port: "4001"
    Terminator: "SEMICOLON_FF"
    Address: "002"
```

Sem `Address`, o driver recusa a leitura antes de enviar qualquer coisa. Confira o endereço no painel do aparelho. **Não use o endereço `254`** (broadcast) em produção: todos os aparelhos do fio respondem a ele.

## Requisitos de conexão serial-Ethernet

- **Modo do instrumento:** modo nativo 937B (não emulação 937A).
- **Serial (padrão de fábrica):** `9600` baud, `8N1`, sem controle de fluxo por hardware.
- **Conversor serial-Ethernet:** modo TCP transparente, sem tradução de quebra de linha.
- **Um cliente por vez:** se um IOC EPICS também fala com o mesmo conversor, pare-o antes; as perguntas dos dois se misturariam no fio.

## O que o perfil lê (101 valores, 3 grupos)

Cada grupo vira uma leitura periódica (AutoEvent) no `devices.yaml`. Perguntas repetidas dentro de um grupo saem uma vez só.

```mermaid
flowchart LR
    A["Pressures<br/>a cada 1 s<br/>20 valores, 4 perguntas"]
    B["Settings<br/>a cada 60 s<br/>68 valores, 57 perguntas"]
    C["Identity<br/>a cada 1 h<br/>13 valores, 13 perguntas"]
```

| Grupo | Valores | Perguntas |
|---|---|---|
| `Pressures` | pressões dos canais 1–6; estado de acionamento dos 12 relés (`0`/`1`); estado dos cold cathodes 1 e 3 | `PRZ?`, `SSA?`, `T1?`, `T3?` |
| `Settings` | setpoint, histerese, direção e modo dos 12 relés; proteção, controle, histerese, fast relay, canal de controle, modo e atraso dos cold cathodes 1 e 3; liga/desliga dos canais 1–6 | `SPm?`, `SHm?`, `SDm?`, `ENA?`, `PRO`, `CSP`, `CHP`, `FRC`, `CSE`, `CTL`, `TDC`, `CPn?` |
| `Identity` | número de série, 6 versões de firmware, módulos, tipos de sensor, unidade, atraso RS-485 | `SN?`, `FV1?`…`FV6?`, `MT?`, `STA?`…`STC?`, `U?`, `DLY?` |

Como ler os códigos:
- `RelayNSetpointStatus` (de `SSA?`): `0` desligado, `1` acionado.
- `RelayNMode` (de `ENA?`): `0` CLEAR, `1` SET, `2` ENABLE.
- `ColdCathodeNStatus` (de `Tn?`): `W` aguardando, `O` desligado, `G` bom, `C` controle, `P` proteção, `R` painel traseiro, `H` alto, `L` baixo.

Todos os valores são `String`. Uma pressão pode vir como número (`3.40E-08`) ou como estado (`OFF`, `NOGAUGE`, `LO<E-03`), e uma recusa vem como `NAK...`. Guardar a recusa como texto evita que uma única pergunta recusada derrube o grupo inteiro.

## O que ficou de fora, de propósito

- Tudo que tem `!`: são ajustes (escritas).
- `@254SEM!TXT`: o IOC EPICS envia isso ao iniciar; é uma escrita, em broadcast.
- `ATMn`, `VACn`, `ATZn`, `FDn`, `FDS`, `XDL`: calibração, zero, padrão de fábrica e firmware. São ações, mesmo terminando em `?`.
- `PCn?`: pressão combinada; no aparelho testado a combinação está desligada e a resposta é sempre `NAK`.

A lista veio do IOC EPICS `aro/device-iocs/mks937b-epics-ioc` mais o capítulo 9 do manual (937B Controller Instruction Manual). O teste [mks937b_profile_test.go](../../../device-services/device-ascii-stream/internal/driver/mks937b_profile_test.go) confere que o perfil só lê e repete as respostas gravadas do aparelho real.

[Perfis de equipamento](../../PROFILES.md) · [Início da wiki](../../README.md)
