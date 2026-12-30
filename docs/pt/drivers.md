# Drivers e bibliotecas nativas

[← README](../../README.pt.md) · *[English](../en/drivers.md)*

As bibliotecas dos fabricantes são carregadas **em tempo de execução** com purego (Linux, macOS) ou o carregador do Windows. Nada é ligado ao binário e os builds usam `CGO_ENABLED=0`. Biblioteca ou símbolo ausente retorna um erro `ErrUnavailable` que lista todos os caminhos tentados.

## Onde a biblioteca é procurada

Ordem: o caminho que você configurar (arquivo ou pasta), as pastas da aplicação abaixo e, por fim, a busca do sistema.

| Sistema | Pastas da aplicação |
|---|---|
| Windows x64 | `%LOCALAPPDATA%\FD\native`, `<exe>\native` |
| Linux amd64/arm64 | `<exe>/native`, `/usr/local/lib`, `/usr/local/lib64` |
| macOS | `<exe>/native`, `/opt/homebrew/lib`, `/usr/local/lib`, `/opt/local/lib` |

## Nomes dos arquivos

| | Linux | Windows | macOS |
|---|---|---|---|
| RTL-SDR | `librtlsdr.so.0` | `rtlsdr.dll` | `librtlsdr.0.dylib` |
| Airspy | `libairspy.so.0` | `airspy.dll` | `libairspy.0.dylib` |
| Airspy HF+ | `libairspyhf.so.1` | `airspyhf.dll` | `libairspyhf.1.dylib` |
| SoapySDR | `libSoapySDR.so.0.8` | `SoapySDR.dll` | `libSoapySDR.0.8.dylib` |

## Instalação das bibliotecas

- **Linux, RTL-SDR:** o RTL-SDR Blog V4 precisa da biblioteca do RTL-SDR Blog ou da osmocom 2.0.2 ou mais nova. Compile a versão do repositório com CMake e rode `ldconfig`. Crie as regras udev e bloqueie o driver `dvb_usb_rtl28xxu` do kernel.
- **Linux, Airspy e SoapySDR:** pacotes da distribuição `libairspy0`, `libsoapysdr0.8` e os módulos do SoapySDR.
- **Linux, Airspy HF+:** pacote da distribuição `libairspyhf1` (arm64 e amd64), que já instala a regra udev do aparelho (USB `03eb:800c`).
- **Windows, Airspy HF+:** a `airspyhf.dll` de 64 bits e a sua `libusb-1.0.dll`, do projeto da biblioteca (<https://github.com/airspy/airspyhf>) ou dos pacotes do airspy.com, em `%LOCALAPPDATA%\FD\native`.
- **Windows:** os zips oficiais (DLLs x64) em `%LOCALAPPDATA%\FD\native`. O dispositivo precisa usar o driver WinUSB (Zadig).
- **macOS:** Homebrew `librtlsdr`, `airspy`, `airspyhf`, `soapysdr`.

O [fd-airband](https://github.com/jmceara/fd-airband) traz scripts que verificam e instalam tudo isso para você.

## Comportamentos que vale conhecer

- **RTL-SDR no Windows:** use a biblioteca do [RTL-SDR Blog](https://github.com/rtlsdrblog/rtl-sdr-blog/releases) (testada a V1.4.1). A `rtlsdr.dll` v0.7.0-190 do librtlsdr, a que vem no PothosSDR 2021.07.25, derrubou o processo em `rtlsdr_close` depois de 9 de 10 leituras assíncronas de um RTL-SDR v3; a V1.4.1, em nenhuma de 12.
- **RTL-SDR** lê com `read_async` por padrão: o `read_sync` mantém uma única transferência em andamento e perdeu amostras nos testes. Os blocos têm 32 ms, a menos que o host peça outro tamanho antes do `Start` (`driver.BlockSizer`): blocos maiores custam menos por segundo, menores perdem menos depois de uma ressintonia. O bias-tee fica desligado se não for pedido; algumas unidades o forçam pela EEPROM (`BiasTeeLocked`). Dongles iguais precisam de seriais diferentes (`rtl_eeprom -s`). O ganho manual pode vir antes do primeiro `SetCenter`: a biblioteca RTL-SDR Blog amostra direto sozinha enquanto a frequência guardada está abaixo da faixa do sintonizador (0 Hz logo depois de abrir) e reinicializa o sintonizador quando uma sintonia o traz de volta, o que joga o ganho para o AGC do próprio sintonizador; por isso o driver reaplica o ganho numa sintonia de abaixo de 30 MHz para acima e quando o *direct sampling* é desligado.
- ***Direct sampling*** (`driver.DirectSampler`, RTL-SDR e rtl_tcp) alimenta o ADC sem o sintonizador: `DirectOff`, `DirectI` ou `DirectQ`, escolhido antes do ganho e do centro. `DirectSamplingFor` dá a escolha automática: a entrada Q abaixo de 24 MHz num R820T (RTL-SDR Blog V3), o sintonizador nos demais; o RTL-SDR Blog V4 tem um conversor na frente e nunca é trocado. Numa entrada do ADC não há ganho do sintonizador (nenhum é oferecido; o último volta a valer na volta). O ADC amostra a 28,8 MHz: acima de 14,4 MHz duas imagens se sobrepõem e quem as separa é a antena ou um filtro.
- **Airspy** corrige a frequência por software (a libairspy não tem chamada de PPM). A alimentação da antena **continua ligada depois que o programa fecha**; a abertura sempre grava o estado configurado.
- **Airspy HF+** (`driver/airspyhf`, biblioteca `libairspyhf`, não a `libairspy`) entrega só `cf32`, nas taxas que o aparelho informa (cerca de 192 a 912 kS/s), e sintoniza 0,5 kHz–31 MHz e 60–260 MHz, sem nada no meio. `GainAuto` é o AGC de HF; o estágio `ATT` (atenuação, 0–48 dB em passos de 6 dB) desliga o AGC; o estágio `LNA` (0 ou 6 dB) não mexe nele; os estágios `AGC` (0 ou 1) e `AGC_THRESHOLD` (0 baixo, 1 alto) permitem um só `GainSpec` com todos os ajustes de entrada (com `AGC` informado, o `ATT` não o desliga por conta própria). O `SetPPM` soma à calibração guardada no aparelho e nunca a regrava. A alimentação de antena só existe com uma libairspyhf posterior à 1.6.8 e um aparelho que a informe; fechar a desliga.
- **SoapySDR** exige a API 0.8. A chave do bias-tee só aparece quando o módulo responde por essa opção.
- **rtl_tcp** reconecta no mesmo endereço com espera crescente (1 s a 30 s) e reaplica os ajustes. 2,048 MS/s usa cerca de 32 Mbit/s.
- **SpyServer** (`spyserver://host:5555`) transmite só as taxas que o servidor decima; um cliente controla o receptor, os outros são somente leitura (podem sintonizar dentro da faixa que o servidor permite e, fora disso, recebem o que o controlador escolheu, informado em `Block.Center`). O protocolo não tem ganho em dB, nem ppm, nem alimentação de antena.
- **Receptores remotos por endereço** (`driver/remote`, que não carrega biblioteca, e `driver/remote/registry`): `registry.Default().Open(ctx, url, opts)` abre `rtl_tcp://host[:1234]`, `spyserver://host[:5555]` (também `sdr://`), `soapy://remote=host[:55132][,remote:driver=…]` (SoapyRemote pela biblioteca SoapySDR, `driver=remote`; precisa do módulo SoapyRemote nesta máquina) e `sdrpp://host[:5259]` (`driver/sdrpp`) e `kiwisdr://[nome[:senha]@]host[:8073]` (também `kiwi://`; `driver/kiwisdr`). `OpenOptions.NoReconnect` deixa a reconexão para quem chamou, por exemplo um `device.Lease`, que então a informa. `ParseFor(driver, s)` também aceita só `host:porta` para um driver configurado. `URL.String()`, `Mask` e `MaskError` escondem um `usuário:senha@` e o valor de argumentos com cara de senha, então erros e logs nunca os mostram. `registry.Registry.Probe` conecta, lê modelo, faixas e taxas e, com `Measure`, recebe o fluxo por um tempo para comparar o que chega com o que o fluxo precisa (`Mbps`: 2,048 MS/s em cu8 ≈ 32,8 Mbit/s, cs16 dobra). `SmallestCovering` escolhe o estágio mais leve do SpyServer que ainda cobre uma taxa, `SpanHz` a faixa que um fluxo mostra. `Link` avalia um fluxo em andamento em janelas de 10 s: lento abaixo de 90 % da taxa nominal ou com qualquer bloco perdido no caminho, normal de novo a 97 %.
- **Servidor SDR++** (`driver/sdrpp`, `sdrpp://host:5259`, um computador rodando `sdrpp --server`): Go puro, escrito a partir dos fatos de interface do servidor (não há especificação publicada e a interface muda entre revisões do SDR++; este cliente segue a revisão de dezembro de 2026). O servidor aceita um cliente (um segundo recebe `ErrBusy`) e é dono da taxa, da fonte e do ganho (são controles da própria interface dele): `Capabilities` oferece só a taxa que ele anuncia, `SetSampleRate` só aceita essa, ganho só automático, sem ppm, sem alimentação de antena, faixa de sintonia desconhecida. Pede amostras de 16 bits (`Samples8` corta o tráfego pela metade, `SamplesFloat` dobra) **sem compressão** e entrega blocos `cf32`, porque o servidor muda a escala a cada bloco. Uma troca de taxa no servidor marca o próximo bloco `Retuned`; respostas de erro e blocos comprimidos não pedidos são contados (`Refused`); reconexão como no rtl_tcp (a frequência é sintonizada de novo e o fluxo reiniciado).
- **KiwiSDR** (`driver/kiwisdr`, `kiwisdr://host:8073`): Go puro, por WebSocket (`internal/wsclient`, RFC 6455). O projeto não publica especificação do protocolo; o cliente foi escrito a partir de descrições públicas e de clientes com licença permissiva, listados em `protocol.go`, e só foi testado contra um servidor simulado. Cada conexão ocupa um canal do receptor e o sintoniza sozinha, de 10 kHz a 30 MHz. O fluxo é `cs16` na única taxa do servidor, 12 ou 20,25 kS/s (`MeasuredRate` é a que ele mediu com o GPS), em blocos de 512 amostras (43 ms a 12 kS/s). Ganho: o AGC do servidor, ou de 0 a 120 dB, só para esta conexão. Sem ppm (o servidor se corrige), sem alimentação de antena. Um servidor com todos os canais ocupados, desligado, ou que já tem a única conexão que aceita de cada endereço, dá `ErrBusy`; senha recusada, `ErrPassword`. TLS, amostras comprimidas e o redirecionamento de um proxy não são suportados. Os receptores são de outras pessoas: o cliente não pede para suspender os limites de tempo deles, envia um nome (`ClientName`) e espera cada vez mais por um servidor que aceita e logo derruba.
- **Arquivos IQ:** I,Q intercalados sem cabeçalho (`.cu8`, `.cs16`, `.cf32`) e um `.json` ao lado com `center_hz`, `rate`, `format` e `captured_at`.

## Regras de chamada para quem contribui

- Use `native.Call` nos caminhos de controle e `native.CallArgs`, com um slice pré-alocado, nos laços quentes.
- Passe parâmetros de saída por `native.Out`; o endereço de uma variável local convertido em `uintptr` não escapa.
- Callbacks do `purego` nunca são liberados: crie um por driver e despache pelo ponteiro de contexto do C.
- Um binário Linux que importa purego é ligado dinamicamente mesmo com `CGO_ENABLED=0`.

## Transmitir (em andamento)

`driver.Transmitter` é a interface de um dispositivo que transmite. Ela é separada de `driver.Device`: um receptor nunca
transmite por acidente. O programa não a usa direto: embrulha com `txguard.New(tx, politica)`, que mantém a transmissão dentro
do que o operador permitiu.

- **Desligada por padrão.** O `txguard.Policy` zerado não permite nada. `Enabled` é o consentimento explícito; desligado,
  toda chamada é recusada (`errors.Is(err, driver.ErrTxDenied)`) e o rádio nunca é chamado.
- **Frequência.** Só vale uma frequência central cuja largura ocupada (`OccupiedHz`) caiba inteira numa das `Bands`.
- **Nível.** `MaxGainDB` limita o ganho de transmissão; `MaxAmplitude` limita a magnitude digital (amostras mais altas são
  cortadas e contadas, NaN vira silêncio); `MaxDuration` encerra a transmissão sozinha.
- **Configurar pelo guarda.** A frequência central e o ganho devem ser definidos pelo guarda antes de `StartTx`; os valores
  padrão do rádio nunca são usados. Retirar `Enabled` com `SetPolicy` interrompe na hora uma transmissão em andamento.
- **Simulação.** Com `DryRun` o guarda monta e consome o fluxo inteiro, aplica todas as verificações e nunca chama o rádio.

O guarda limita o que o programa pede. Ele não mede o que sai da antena: a potência depende do rádio, do ganho, de qualquer
amplificador e do filtro depois dele. Transmitir dentro da lei (licença, plano de faixas, filtragem) é responsabilidade do
operador. O `driver/fake` tem um transmissor (`fake.NewTx`) para testes. O driver Soapy implementa `Transmitter` para
HackRF, PlutoSDR e LimeSDR (fluxo `CF32`; o HackRF é half duplex: o receptor em uso espera a transmissão e
continua sozinho, com um salto em `Block.Seq`; o que se ajusta no transmissor enquanto isso vale no `StartTx`; ao parar, o ganho
volta a 0). No LimeSDR o receptor para por um instante depois de cada transmissão, porque sem isso a biblioteca deixa a seguinte
na fila. Um HackRF com PortaPack precisa estar no modo HackRF. Um módulo só de recepção é reconhecido pelo número de canais de transmissão. O `txkit` gera as amostras
(portadora, tom, Morse com envelope suave, sequências de tons de fase contínua com filtro gaussiano para modos tipo FT8/FT4, áudio em USB, LSB, AM ou FM,
horário de slot UTC; não codifica mensagens) e o `cmd/txprobe` experimenta: simulação por padrão, `-enable` exige `-band`,
`-freq` e `-gain`. Faixa de transmissão dos rádios: LimeSDR Mini a partir de 10 MHz, PlutoSDR a partir de 70 MHz (325 MHz no
firmware original), HackRF a partir de 1 MHz.

## Tudo o que o rádio oferece (`driver.Configurable`)

Um dispositivo que implementa `driver.Configurable` descreve e altera cada controle do seu módulo, para que o programa possa
mostrar e ajustar tudo e nada fique escondido atrás da biblioteca: `Settings()` (cada ajuste do módulo com tipo, valor atual,
faixa e opções: bias tee, caminho do LNA, calibração, fonte de clock...), `SetSetting`, `GainElements(tx)` (cada estágio da
cadeia de ganho com faixa e valor: LNA, TIA, PGA, PAD, IAMP...), `SetGainElement`, `AntennaPorts(tx)`, `BandwidthRanges(tx)` e
`SetBandwidth`. O driver Soapy o implementa para todo rádio que abre; `TestHW_DescribeRadio` imprime tudo de um dispositivo real
(LimeSDR Mini: LNA/TIA/PGA no RX, PAD/IAMP no TX, cinco portas de RX e quatro de TX, faixas do filtro).

O `cwrx` é o lado de recepção do Morse: `cwrx.Envelope` leva o tom para DC e mede o envelope da manipulação, `cwrx.Decode` devolve o texto e a velocidade (estimada pelo próprio sinal, sem configuração). Verificado em rádios reais: um LimeSDR Mini enviou `CQ TEST` a 15 wpm e um RTL-SDR o decodificou de volta.

Todos os drivers a implementam, menos o `sdrpp` (os ajustes são do servidor). As chaves que têm o mesmo sentido em
todos são as constantes `driver.Setting*`. O que cada um oferece:

| Driver | Ajustes | Estágios de ganho | Banda do filtro |
|---|---|---|---|
| `rtlsdr` | AGC do RTL, amostragem direta, offset tuning (onde o sintonizador tem) | `TUNER` | sim, se a biblioteca tiver `rtlsdr_set_tuner_bandwidth` |
| `airspy` | AGC do LNA, AGC do mixer | `LNA`, `MIX`, `VGA` | segue a taxa de amostragem |
| `airspyhf` | AGC, limiar do AGC | `ATT` (atenuação), `LNA` | segue a taxa de amostragem |
| `rtltcp` | AGC do RTL, amostragem direta, offset tuning (os últimos valores enviados) | nenhum: o protocolo não os lista | não |
| `spyserver` | índice de ganho, quando este cliente controla o servidor | nenhum | segue a taxa de amostragem |
| `kiwisdr` | AGC | `GAIN` | não |
| `soapy` | o que o módulo listar, mais as correções de nível DC e de balanço de I/Q | o que o módulo listar | o que o módulo listar |

## Nível DC e balanço de I/Q (`rx`)

Receptores de conversão direta mostram um pico no centro do espectro. Um rádio que sabe removê-lo oferece o ajuste
`dc_offset_auto`; para qualquer outro dispositivo, local ou remoto, ponha um `rx.Corrector` no caminho de recepção:

```go
cor := rx.NewCorrector(rx.DCOnly) // ou rx.DCAndIQ, rx.Off
// na goroutine que consome os blocos do sink
b = cor.Process(b) // libera o bloco que substitui
```

Os blocos corrigidos são `FormatCF32`; leia `Block.Format`. `SetMode` muda o modo durante a recepção. Só o nível
constante é removido: o ruído do oscilador local em volta do centro continua, e só sintonizar fora do sinal o evita.

## Descrever todos os controles

Um programa monta a tela só com o que o dispositivo informa, sem tabela própria:

| Fonte | O que informa |
|---|---|
| `Capabilities` | taxas de amostragem, faixa de sintonia, valores do ganho geral, ganho automático, bias tee (e se está travado), ppm e seu limite |
| `Configurable.Settings` | chaves e escolhas com valor atual, faixa ou opções, unidade, somente leitura |
| `Configurable.GainElements` | cada estágio de ganho: faixa, passo ou tabela de valores, valor atual |
| `Configurable.BandwidthRanges`, `AntennaPorts` | larguras de filtro, portas (também o ajuste `antenna`) |
| `rx.Corrector.Setting` | a remoção de nível DC no caminho de recepção, para qualquer dispositivo |

`SetBandwidth(false, 0)` é automático: o módulo escolhe quando a faixa dele começa em 0; senão, o driver usa a largura que
`driver.FitBandwidth` dá para a taxa de amostras, de novo a cada taxa nova. Os módulos do HackRF e do LimeSDR não escolhem: com
0, o primeiro usa o filtro mais estreito e o segundo mantém o último. `driver.BandwidthReader` diz a largura em uso.

O que não dá para saber:

| Dispositivo | Desconhecido |
|---|---|
| `rtltcp` | os ganhos em dB (só quantos são: o ajuste `gain_index`) e todos os valores atuais (mostra o último enviado) |
| `spyserver` | ganhos em dB: só o índice |
| `sdrpp` | ganho, ppm e bias tee são do servidor e não são informados |
| `soapy` | limite do ppm, banda e antena atuais antes de ajustar, ajustes que o módulo lista sem faixa nem opções |
| `airspy`, `airspyhf` | ganhos atuais antes de ajustar: as bibliotecas não informam. O HF+ guarda o ajuste de entrada de quem o usou antes, por isso é aberto com AGC ligado, sem atenuação e sem pré-amplificador |
