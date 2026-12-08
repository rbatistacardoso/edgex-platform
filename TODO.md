# TODO — profile-lab (branch `feat/profile-lab`)

Plano retomável. Marque `[x]` ao terminar cada passo.

Objetivo: uma ferramenta em que um agente **supervisor** enxerga o tráfego TCP cru entre o
driver ASCII e o instrumento, e orienta um agente **executor** que escreve e testa o profile
sem ver o fio, como o EdgeX.

Decisões:
- Tudo dentro do módulo do driver, em `device-services/device-ascii-stream/profile-lab/`,
  porque o laboratório usa o próprio pacote `internal/driver` (o mesmo código que roda no
  EdgeX). Nada muda no driver nem na imagem Docker (`go build ./cmd` não inclui a pasta).
- Um único binário: `profile-lab tap` (proxy espião para uso humano), `profile-lab mcp`
  (servidor MCP com proxy embutido + driver real) e `profile-lab run` (abre o Claude Code com
  os dois agentes).
- MCP implementado à mão (JSON-RPC por stdio), sem dependência nova.
- Os agentes são agentes do Claude Code (`--agents` + `--agent`). A cegueira do executor é
  garantida pela lista de ferramentas dele, não só pelo prompt.
- Segurança: sondagem direta (`wire_probe`) só com regex de permissão; escrita só com
  `--allow-writes`. Os padrões são seguros para hardware real (desligado).
- Simulador: `ascii-sim` ganha a persona `tc200` (`ASCII_PERSONA=tc200`), um controlador de
  temperatura fictício com terminador CR, banner na conexão, alarmes espontâneos e uma
  resposta de várias linhas. A persona padrão continua igual.

Passos:
- [x] 1. Persona `tc200` no ascii-sim + testes.
- [x] 2. `profile-lab`: proxy espião (`tap`) + testes.
- [x] 3. `profile-lab`: execução pelo driver real (leitura/escrita/checagem de profile) + testes.
- [x] 4. `profile-lab`: servidor MCP + testes.
- [x] 5. `profile-lab run`: prompts dos agentes e lançador do Claude Code.
- [x] 6. Simuladores rodando em segundo plano e teste ponta a ponta com o Claude.
- [x] 7. README (inglês), docs/LABORATORIO-PROFILES.md (português), Makefile, índice da wiki.

Depois (fora deste ramo):
- Modo `edgex`: executor lendo pelo core-command de uma pilha EdgeX real.
- Gravar o tráfego de um instrumento real e transformá-lo em cenário do simulador/teste.
- Recursos do driver que o laboratório pode apontar como faltantes (descartar banner,
  ignorar mensagens espontâneas, respostas de várias linhas).
