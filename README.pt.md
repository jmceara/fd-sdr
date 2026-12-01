# FD SDR

*[English](README.md)*

**Uma biblioteca de rádio definido por software para Go, sem cgo:** drivers de receptores, um
gerenciador de dispositivos com reconexão automática e os blocos de DSP de um receptor multicanal. É a
base do [fd-airband](https://git.jonis.com.br/jmaurin/fd-airband).

> [!WARNING]
> **Este software foi criado com ferramentas de inteligência artificial. Não há garantia alguma, e o uso é
> inteiramente por sua conta e risco.** Não pode ser usado para fins de aviação ou de segurança.
> Receber, gravar ou compartilhar comunicações de rádio pode ter restrições onde você mora: cumprir a lei
> é responsabilidade sua. Leia o [aviso completo](DISCLAIMER.pt.md).

## O que há aqui

| Pacote | O que faz |
|---|---|
| `driver` | interfaces `Device`, `Sink`, `Block` e `Pool`, formatos de amostra, erros |
| `driver/rtlsdr`, `driver/airspy`, `driver/soapy` | RTL-SDR, Airspy R2/Mini e SoapySDR; bibliotecas carregadas em execução |
| `driver/rtltcp` | cliente `rtl_tcp` em Go puro, com reconexão |
| `driver/iqfile` | reprodução e gravação de arquivos IQ, com um JSON ao lado |
| `driver/fake` | fonte sintética para testes |
| `device` | descoberta, reserva exclusiva, seriais repetidos, reconexão, eventos |
| `channelizer` | banco de filtros overlap-save: muitos canais estreitos de uma captura larga |
| `dsp`, `dsp/fft`, `dsp/spectrum`, `dsp/simd` | filtros, reamostradores, AGC, FFT `complex64`, quadros de espectro, kernels SSE2/AVX2/NEON |

## Primeiros comandos

```bash
go run ./cmd/sdrprobe -list                       # receptores encontrados neste computador
go run ./cmd/sdrprobe -freq 125 -seconds 10       # lê 10 s do primeiro RTL-SDR
go run ./cmd/iqrec -freq 125 -seconds 5 -out captura.cu8
go test ./...                                     # não precisa de rádio
```

## Documentação

| Assunto | |
|---|---|
| [Primeiros passos](docs/pt/primeiros-passos.md) | usar a biblioteca em um programa, primeiras amostras |
| [Drivers e bibliotecas nativas](docs/pt/drivers.md) | instalação por sistema, ordem de busca, comportamento de cada driver |
| [Ferramentas de linha de comando](docs/pt/ferramentas.md) | `sdrprobe` e `iqrec` |
| [Compilação e testes](docs/pt/compilacao.md) | plataformas, testes, benchmarks |
| [Como contribuir](CONTRIBUTING.pt.md) | padrões de código |

## Situação

Em desenvolvimento inicial (`v0.x`): as interfaces podem mudar. Somente 64 bits: Linux amd64/arm64,
Windows amd64 e macOS amd64/arm64 (o macOS não foi testado em hardware). Enquanto não houver versões
publicadas, os projetos que usam a biblioteca esperam que ela esteja clonada ao lado deles
(`../fd-sdr`).

## Sobre o nome

O **fd** (mãe-da-lua, *Nyctibius griseus*) é uma ave noturna encontrada no Brasil e em boa parte das
Américas Central e do Sul. De dia ele fica imóvel na ponta de um tronco, parecendo um galho quebrado, e
pequenas fendas nas pálpebras permitem perceber movimentos mesmo de olhos fechados. Um observador quieto
a quem pouca coisa escapa: essa é a ideia por trás destes programas receptores.

Este é um projeto independente de código aberto, sem vínculo, patrocínio ou endosso de qualquer empresa
ou produto que use o nome FD.

## Licença

[Apache License 2.0](LICENSE) · [avisos de terceiros](THIRD_PARTY_NOTICES.md) · [aviso de responsabilidade](DISCLAIMER.pt.md)
