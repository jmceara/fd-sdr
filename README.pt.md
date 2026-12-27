# FD SDR

*[English](README.md)*

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="branding/svg/logo-on-dark.svg">
    <img src="branding/svg/logo-on-light.svg" alt="fd-sdr" width="420">
  </picture>
</p>

**Uma biblioteca de rádio definido por software para Go, sem cgo:** drivers de receptores, um
gerenciador de dispositivos com reconexão automática e os blocos de DSP de um receptor multicanal. É a
base do [fd-airband](https://github.com/jmceara/fd-airband) e do [fd-datalink](https://github.com/jmceara/fd-datalink).

> [!WARNING]
> **Este software foi criado com ferramentas de inteligência artificial. Não há garantia alguma, e o uso é
> inteiramente por sua conta e risco.** Não pode ser usado para fins de aviação ou de segurança.
> Receber, gravar ou compartilhar comunicações de rádio pode ter restrições onde você mora: cumprir a lei
> é responsabilidade sua. Leia o [aviso completo](DISCLAIMER.pt.md).

## O que há aqui

| Pacote | O que faz |
|---|---|
| `driver` | interfaces `Device`, `Sink`, `Block` e `Pool`, formatos de amostra, erros |
| `driver/rtlsdr`, `driver/airspy`, `driver/airspyhf`, `driver/soapy` | RTL-SDR, Airspy R2/Mini, Airspy HF+ e SoapySDR (com antena, ganho por estágio e ajustes do módulo; transmissão com HackRF, LimeSDR e PlutoSDR); bibliotecas carregadas em execução |
| `driver/rtltcp` | cliente `rtl_tcp` em Go puro, com reconexão |
| `driver/spyserver` | cliente SpyServer em Go puro (decimação, modo somente leitura, reconexão) |
| `driver/sdrpp` | cliente em Go puro de um servidor SDR++ (`sdrpp --server`), com reconexão |
| `driver/kiwisdr` | cliente em Go puro de um receptor de ondas curtas KiwiSDR (I/Q de um dos canais dele), com reconexão |
| `driver/remote`, `driver/remote/registry` | um endereço abre qualquer receptor remoto (`rtl_tcp://`, `spyserver://`, `soapy://remote=`, `sdrpp://`, `kiwisdr://`): leitura do endereço, mascaramento de credenciais, teste de conexão que mede o enlace e avaliação de rede lenta |
| `driver/iqfile` | reprodução e gravação de arquivos IQ, com um JSON ao lado |
| `driver/txguard` | política de segurança de um transmissor: faixas permitidas, tetos de ganho e de amplitude, limites de tempo |
| `txkit`, `cwrx` | amostras para transmitir (portadora, tom, Morse, sequências de tons) e um receptor de Morse |
| `driver/fake` | fonte sintética para testes |
| `device` | descoberta, reserva exclusiva, seriais repetidos, reconexão, eventos |
| `eeprom` | renomeia um dongle (serial e, se quiser, fabricante e produto) com o `rtl_eeprom` externo: acha a ferramenta, confere se o dongle está livre, faz cópia do EEPROM, exige confirmação digitada, relê o que gravou e traz a interface HTTP pronta ([página](docs/pt/eeprom.md)) |
| `channelizer` | banco de filtros overlap-save: muitos canais estreitos de uma captura larga |
| `autogain` | ganho inteligente de receptores de 8 bits: move a tabela de ganhos conforme a saturação e o piso de ruído |
| `adsb` | receptor Mode S / ADS-B em 1090 MHz: amostras IQ em quadros com marca de tempo de 12 MHz e nível de sinal ([página](docs/pt/adsb.md)) |
| `calib` | erro de frequência do receptor medido numa portadora de frequência conhecida, e sua deriva lenta |
| `plotkit` | o espectro e a cascata de uma interface web: scripts, estilos, traduções, o quadro binário, os ajustes de nível, o filtro de período de uma página de contadores, a moldura de uma página de configurações e a aparência da página (temas, layouts, densidade, seguidos de uma página hospedeira) ([contrato](docs/pt/plotkit.md)) |
| `dsp`, `dsp/fft`, `dsp/spectrum`, `dsp/simd` | filtros, reamostradores, AGC, FFT `complex64`, quadros de espectro, kernels SSE2/AVX2/NEON |

## Primeiros comandos

```bash
go run ./cmd/sdrprobe -list                       # receptores encontrados neste computador
go run ./cmd/sdrprobe -doctor                     # por que nenhum dongle aparece: biblioteca, driver USB, regras de acesso
go run ./cmd/sdrprobe -freq 125 -seconds 10       # lê 10 s do primeiro RTL-SDR
go run ./cmd/iqrec -freq 125 -seconds 5 -out captura.cu8
go run ./cmd/adsbprobe -beast :30005                 # ADS-B: estatísticas na tela, mensagens por TCP
go test ./...                                     # não precisa de rádio
```

## Diagnóstico: comandos para achar problemas

| Comando | O que faz |
|---|---|
| `sdrprobe -list` | Lista os receptores de todos os drivers e sai. |
| `sdrprobe -doctor` | Explica por que nenhum dongle aparece e **só lê**: programa de 64 bits, biblioteca presente, com a arquitetura certa e carregando, driver USB (Windows: **WinUSB** na interface 0, instalado com o [Zadig](https://zadig.akeo.ie/); Linux: sem o driver de TV DVB-T segurando o dongle, regra de acesso) e o que cada driver lista, com os passos para corrigir cada problema. Código de saída 1 quando algo impede um dongle desejado. |
| `sdrprobe -doctor -v` | Mostra também todos os lugares procurados para a biblioteca e o ambiente. |
| `sdrprobe -doctor -json` | O mesmo relatório em JSON (traz números de série: confira antes de colar em público). |
| `sdrprobe -lib <arquivo ou pasta>` | Usa uma biblioteca que não está nos lugares usuais. |
| `sdrprobe -h`, `iqrec -h`, `adsbprobe -h` | Todas as opções, com exemplos. |
| `txprobe -h` | Experimenta um transmissor. Por padrão só simula: transmite apenas com `-enable`, faixa, frequência e ganho. |

O mesmo relatório existe em Go como o pacote `diag` (`diag.Run`), para uma aplicação hospedeira que queira oferecê-lo.

## Dividir um dispositivo dentro de um processo

O pacote `share` é um contrato neutro e pequeno: um provedor que tem um dongle aberto responde a um pedido (frequências)
com uma oferta (simultânea, em revezamento ou recusada com o motivo) e um lease que entrega cópias dos blocos. Nenhum
receptor importa o outro; a aplicação hospedeira liga os dois. Programas separados não dividem dongle.
`share.Group` separa frequências que não cabem em uma janela nas janelas entre as quais um receptor reveza.

## Documentação

| Assunto | |
|---|---|
| [Primeiros passos](docs/pt/primeiros-passos.md) | usar a biblioteca em um programa, primeiras amostras |
| [Drivers e bibliotecas nativas](docs/pt/drivers.md) | instalação por sistema, ordem de busca, comportamento de cada driver |
| [Ferramentas de linha de comando](docs/pt/ferramentas.md) | `sdrprobe`, `iqrec` e `adsbprobe` |
| [Receptor ADS-B](docs/pt/adsb.md) | o demodulador de 1090 MHz: como funciona, o que ele encontra |
| [Servir um dongle](docs/pt/serve.md) | servidores rtl_tcp e SpyServer sobre um dongle compartilhado |
| [Renomear um dongle](docs/pt/eeprom.md) | o serial no EEPROM: por quê, os riscos, as proteções, a interface HTTP |
| [Kit de plotagem](docs/pt/plotkit.md) | espectro e cascata para uma interface web |
| [Compilação e testes](docs/pt/compilacao.md) | plataformas, testes, benchmarks |
| [Como contribuir](CONTRIBUTING.pt.md) | padrões de código |

## Situação

Em desenvolvimento inicial (`v0.x`): as interfaces podem mudar. Somente 64 bits: Linux amd64/arm64,
Windows amd64 e macOS amd64/arm64 (o macOS não foi testado em hardware). Enquanto não houver versões
publicadas, os projetos que usam a biblioteca esperam que ela esteja clonada ao lado deles
(`../fd-sdr`).

## Licença

[Apache License 2.0](LICENSE) · [avisos de terceiros](THIRD_PARTY_NOTICES.md) · [aviso de responsabilidade](DISCLAIMER.pt.md)
