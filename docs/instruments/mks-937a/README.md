# MKS 937A: material de referência

Arquivos usados uma única vez para escrever o profile [`mks-937a.yaml`](../../../config-sync/profiles/mks-937a.yaml). O driver não lê nada daqui.

- `mks937a.proto` e `mks937a*.db`: protocolo StreamDevice e banco de dados do IOC EPICS que já conversava com o controlador. Mostram quais comandos o IOC enviava e como lia as respostas.
- Manuais do fabricante (não ficam no git, por direitos autorais e tamanho; guarde uma cópia local nesta pasta se quiser):
  - *HPS Series 937A Multi-Sensor System — Operation and Maintenance Manual* (MKS Instruments).
  - *937A RS-232/RS-485 Serial Communication Manual* (MKS Instruments).
