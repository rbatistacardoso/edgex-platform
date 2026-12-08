# TC-200 Temperature Controller — Remote Interface (excerpt)

> Fictional instrument served by `simulators/ascii-sim` with `ASCII_PERSONA=tc200`. Like many
> real manuals, this excerpt is incomplete: it says nothing about what the controller sends
> without being asked. Finding that out is the lab's job.

## Connection

The TC-200 accepts one TCP connection on its Ethernet port. Commands are ASCII text ended by a
carriage return (CR, 0x0D). Each command produces one response ended by CR.

## Commands

| Command | Function | Response |
|---|---|---|
| `*IDN?` | Identification | `TC-200,SN <serial>,FW <version>` |
| `T1?` | Temperature of sensor 1 | `T1 <value> C`, value signed with one decimal, e.g. `T1 +023.4 C` |
| `T2?` | Temperature of sensor 2 | `T2 <value> C` |
| `SP?` | Temperature setpoint | `SP <value>`, e.g. `SP +025.0` |
| `SP <value>` | Set the setpoint, 0 to 150 °C | `OK` |
| `OUT?` | State of both outputs | Output states |
| `OUT<n> ON` / `OUT<n> OFF` | Switch output 1 or 2 | `OK` |
| `ALM?` | Last alarm | `ALM <text>`, `ALM NONE` when there is none |

## Errors

| Response | Meaning |
|---|---|
| `ERR 01` | Unknown command |
| `ERR 02` | Invalid parameter |
| `ERR 03` | Value out of range |
