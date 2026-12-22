# Ferramentas de linha de comando

[← README](../../README.pt.md) · *[English](../en/tools.md)*

## sdrprobe

Lista os receptores e mede uma leitura: taxa em MS/s, falhas, perdas e uso de CPU.

```bash
go run ./cmd/sdrprobe -list
go run ./cmd/sdrprobe -driver rtlsdr -freq 125 -rate 2048000 -seconds 30
go run ./cmd/sdrprobe -testmode -seconds 30        # RTL-SDR: contador que revela amostras perdidas
go run ./cmd/sdrprobe -freq 125 -levels 124.8,125.3
```

### `-doctor`: nenhum dongle encontrado?

```bash
sdrprobe -doctor            # -v mostra todos os lugares procurados; -json gera o relatório para programas
```

Só lê: não instala nem altera nada e nunca recebe sinal do dongle. Na ordem em que as coisas dão errado, confere se o programa
é de 64 bits; se a biblioteca do fabricante está onde é procurada, é da arquitetura certa e carrega; o driver USB ligado a cada
dongle (Windows: precisa ser **WinUSB** na interface 0, instalado com o [Zadig](https://zadig.akeo.ie/); Linux: sem o driver de
televisão DVB-T segurando e com regra de acesso USB); e o que cada driver lista em seguida. Cada problema traz os passos para
corrigir. O código de saída é 1 quando algo impede um dongle desejado de funcionar. O relatório mostra os números de série:
confira antes de colar em público.

Outras opções: `-list`, `-levels`, `-testmode`, `-sync`, `-block`, `-format`, `-biascycle`.

## iqrec

Grava alguns segundos em um arquivo IQ, com o JSON ao lado, para reproduzir depois.

```bash
go run ./cmd/iqrec -driver rtlsdr -freq 125 -rate 2048000 -seconds 5 -out captura.cu8
go run ./cmd/iqrec -driver rtltcp -addr rtl_tcp://servidor:1234 -freq 125 -out remoto.cu8
```

## adsbprobe

Recebe Mode S e ADS-B em 1090 MHz ([como](adsb.md)), mostra estatísticas a cada segundo e serve as mensagens a outros
programas.

```bash
go run ./cmd/adsbprobe                                   # primeiro RTL-SDR, ganho automático
go run ./cmd/adsbprobe -beast :30005 -avr :30002         # alimenta outros programas
go run ./cmd/adsbprobe -file captura.cu8 -print          # as mensagens de uma gravação
go run ./cmd/adsbprobe -simulate teste.cu8 -seconds 10   # uma gravação sintética, para testar sem antena
```

| Opção | Significado |
|---|---|
| `-beast`, `-avr`, `-avrmlat` | saídas TCP: Beast binário, texto bruto, texto bruto com marca de tempo. Um endereço sem host (`:30005`) fica aberto à rede |
| `-print`, `-mlat` | imprime cada mensagem, sem ou com a marca de tempo |
| `-trusted`, `-squitters`, `-nofixed`, `-only` | o que as saídas levam: só mensagens provadas pela paridade, só DF17/18, nenhuma corrigida, só algumas aeronaves |
| `-file`, `-rate`, `-realtime`, `-loop` | uma gravação no lugar do receptor |
| `-url` | um receptor remoto, ex.: `rtl_tcp://host:1234` |
| `-gain` | `auto` ([como](adsb.md#ganho-automático)), `max`, `agc` ou dB |
| `-adaptive-…` | como o `auto` funciona: controles de faixa e de rajadas, limites, ciclo de medida; 0 é o padrão de cada um |
| `-digitalagc` | RTL-SDR: o RTL2832 escala as amostras; não usar com `-gain auto` |
| `-freq` | frequência central em Hz |
| `-fix` | bits errados corrigidos por mensagem: 0, 1 (padrão) ou 2 |
| `-sensitivity`, `-tries` | procura mais as mensagens fracas, com mais CPU |
| `-modeac`, `-df24`, `-nofixdf`, `-nodc` | respostas Mode A/C; DF24; sem correção do campo de formato; mantém o nível DC |
| `-nocrc` | entrega também mensagens cuja paridade não prova nada; quase todas são ruído, só para experimentos |
| `-stats` | intervalo das estatísticas (padrão 1 s; 0 = só o resumo) |

## Opções comuns

| Opção | Significado |
|---|---|
| `-driver` | `rtlsdr` (padrão), `airspy`, `airspyhf`, `soapy`; no iqrec também `rtltcp`, `fake` |
| `-serial / -index` | qual unidade |
| `-freq` | frequência central em MHz (padrão 125) |
| `-rate` | amostras por segundo (0 = padrão do driver) |
| `-gain` | `auto`, um valor em dB ou `idx:N` (predefinição) |
| `-ppm` | correção de frequência |
| `-seconds` | duração (padrão 10) |
| `-lib` | arquivo ou pasta da biblioteca nativa |
| `-args` | argumentos do dispositivo SoapySDR |
| `-biastee` | alimenta a antena (padrão desligado; leia o aviso) |
