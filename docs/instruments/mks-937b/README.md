# Controlador de vácuo MKS 937B

Este guia resume como o perfil [dev/profiles/mks-937b.yaml](../../../dev/profiles/mks-937b.yaml) lê as pressões e a unidade de um controlador MKS 937B usando o driver `device-ascii-stream`.

## Protocolo e enquadramento

O 937B fala o protocolo nativo da série 900 (`@<endereço><comando>;FF`). Diferente do [MKS 937A](../mks-937a/README.md) (que usa `\r` no Simple Protocol), cada mensagem do 937B termina com os três caracteres `;FF`.

No `devices.yaml`, configure o equipamento com `Terminator: "SEMICOLON_FF"`. O driver acrescenta `;FF` ao enviar cada comando e lê a resposta até o `;FF` de fechamento, removendo o sufixo antes de aplicar `readRegex`.

## Requisitos de conexão serial-Ethernet

- **Modo do instrumento:** modo nativo 937B (não emulação 937A).
- **Endereço:** padrão de fábrica `253`. Nunca use o endereço de broadcast `254` em produção. Se o controlador usar outro endereço, ajuste o prefixo `@253` tanto em `readCommand` quanto em `readRegex` no perfil de produção.
- **Serial (padrão de fábrica):** RS-232, `9600` baud, `8N1`, sem controle de fluxo por hardware.
- **Conversor serial-Ethernet:** modo TCP transparente, sem tradução de quebra de linha.

## Leituras incluídas no perfil

- `Channel1Pressure` .. `Channel6Pressure` (`String`, `R`): compartilham o comando `@253PRZ?`. Como o `device-ascii-stream` agrupa comandos idênticos no mesmo pedido, o comando `AllPressures` lê os 6 canais em uma única troca `@253PRZ?` mais uma troca `@253U?` para `PressureUnit`.
- Os canais usam `valueType: "String"` porque o controlador devolve tanto pressões numéricas quanto estados de texto (`OFF`, `NO_GAUGE`, `LO<E-11`).

[Perfis de equipamento](../../PROFILES.md) · [Início da wiki](../../README.md)
