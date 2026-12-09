# TODO

## Teste com MKS 937B real (somente leitura) — iniciado 2026-12-08

Objetivo: ler um MKS 937B **em produção** pelo conversor serial-ethernet e ver as
leituras no cliente MQTT do Windows. **Nenhuma escrita, em hipótese alguma.**
O IOC EPICS (`aro/device-iocs/mks937b-epics-ioc`) fica parado durante o teste.

Dados do aparelho:
- Conversor: `10.0.4.169`, porta `4001`
- Endereço RS-485: **`002`** (o `048` do IOC é de outro MKS; descoberto com `@254AD?`). Número de série `937A001567`
- Terminador: `;FF` (`SEMICOLON_FF`)

Passos:
- [x] 1. Profile `dev/profiles/mks-937b.yaml` (antes `mks-937b-addr002.yaml`): todas as leituras do IOC, tudo `R`, sem `writeTemplate`
- [x] 2. Checagem: nenhum `readCommand` contém `!`; sem `SEM!TXT`, `ATM`, `VAC`
- [x] 3. Device `MKS-937B-Real-01` em `dev/devices.yaml` só durante o teste; removido no fim (device real mora no fleet, como `MKS-937B-01`)
- [x] 3b. Corrigido `stack/compose.yaml`: bootstrapper nunca encerrava (entrypoint.sh faz `tail -f /dev/null`), deixando a stack em `Created`. mesma correção aplicada em `edgex-fleet-config/compose.yaml` (lint OK)
- [x] 4. Rafael sobe a stack dev (Mosquitto `external-mqtt-broker` em `localhost:1883`)
- [x] 5. Verificar profile/device no core-metadata e logs, antes de falar com o MKS
- [x] 6. Teste ao vivo (2026-12-08): 97 leituras OK, nenhum NAK, nenhum erro; MQTT em `lab-dev/bench-01/gw-01/MKS-937B-Addr002-Profile/MKS-937B-Real-01`
- [x] 6a. Refinamento (2026-12-08): +`T1?`/`T3?` (estado do CC, grupo de 1 s), +`TDC1?`/`TDC3?`, `ENA?` no lugar dos 12 `ENm?`; `PCn?` descartado (combinação desligada). 101 leituras, 74 perguntas por ciclo completo
- [x] 6b. `docs/instruments/mks-937b/README.md` reescrito: endereço no device, 101 leituras, o que ficou de fora
- [x] 6c. `{address}` no device-ascii-stream: o profile marca onde vai o endereço e o device informa `Address: "002"`. Testes novos (`address_test.go`, `mks937b_profile_test.go`); README, COMO-FUNCIONA e PROFILES atualizados. MQTT agora em `.../MKS-937B-Profile/MKS-937B-Real-01`
- [x] 6d. Fleet: `profiles/mks-937b.yaml` e `MKS-937B-01` (`10.0.4.169:4001`, `Address: "002"`) no `dat/proton/control-cabinet`. O deploy espera uma release com o driver novo (TODO do fleet)
- [x] 6e. Nome das imagens derivado do GitLab (`scripts/registry.sh`); fluxo de release sem `make bundle`/`import-stack`: release, depois `STACK_VERSION` e arquivos de `stack/` copiados para o fleet
- [x] 7. (clone do IOC apagado) Rafael avisa o time do IOC sobre as escritas automáticas (`*_INIT`, `@254SEM!TXT`)

Fora do teste, de propósito: tudo que tem `!`, `SEM!TXT` (escrita em broadcast 254),
`ATM?`/`VAC?` (calibração).
