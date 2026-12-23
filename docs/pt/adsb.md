# Receptor ADS-B

*[English](../en/adsb.md)*

O pacote `adsb` transforma as amostras IQ de um receptor sintonizado em 1090 MHz em quadros Mode S, cada um com marca de
tempo de 12 MHz e nível de sinal. Foi escrito a partir das normas públicas (ICAO Anexo 10 Vol. IV, ICAO Doc 9684, RTCA
DO-260B). Ele para no quadro: o significado das mensagens (posições, indicativos) fica para o programa que o usa.

## Como usar

`Demodulator` é o núcleo: entram amostras, saem quadros, sem goroutine. `Receiver` o executa atrás de qualquer
`driver.Device`, ajusta a frequência, a taxa e o ganho, e mantém o relógio certo quando amostras se perdem.

```go
dev, err := rtlsdr.Open(rtlsdr.Options{Rate: adsb.Rate24})
// ...
rx, err := adsb.NewReceiver(dev, adsb.ReceiverConfig{Demod: adsb.Config{Fix: 1}}, func(f *adsb.Frame) {
	fmt.Printf("%x %.1f dBFS\n", f.Bytes(), f.SignalDBFS())
})
err = rx.Run(ctx)
```

`OpenRecording` reproduz um arquivo de amostras no lugar de um receptor. `Server` com `AppendBeast`, `AppendAVR` ou
`AppendAVRTime` alimenta outros programas por TCP.

`ReceiverConfig.Tap` vê cada bloco de amostras antes da demodulação (para um espectro na tela ou um
gravador). Roda na goroutine de `Run`: precisa voltar na hora e copiar o que for guardar.

`Update` muda o ganho, os controles automáticos, as opções do demodulador, a frequência, a correção, o
bias-tee e o AGC digital com `Run` rodando; o relógio, os contadores e os endereços ouvidos ficam. Outra taxa
de amostragem é `ErrRestart`. `Gains` lista os degraus de ganho do dispositivo.

## O que ele recebe

| | |
|---|---|
| Taxas de amostragem | 2,4 MS/s (recomendada) e 2,0 MS/s |
| Formatos de amostra | 8 bits sem sinal, 16 bits com sinal, ponto flutuante de 32 bits |
| Formatos de descida | 0, 4, 5, 11, 16, 17, 18, 19, 20, 21; 24 a pedido |
| Mode A/C | a pedido, em 2,4 MS/s; não há paridade, portanto espere respostas falsas |
| Correção de erros | um bit nos DF 11, 17 e 18 (`Fix: 1`), dois com `Fix: 2`; nenhum por padrão |
| Marca de tempo | contagem de amostras em 12 MHz, contínua; `Discontinuity` marca o primeiro quadro após uma perda |
| Ganho | procurado (`auto`, abaixo); o maior; o AGC do sintonizador; fixo |

Os formatos 0, 4, 5, 16, 20, 21 e 24 não têm verificação própria: a paridade contém o endereço da aeronave. São aceitos
apenas quando esse endereço foi anunciado por uma resposta all-call ou um squitter íntegro no último minuto.

Uma mensagem corrigida precisa de uma segunda prova, porque bits ao acaso parecem uma mensagem com um erro uma vez em
150 000: a aeronave já é conhecida, ou o bit corrigido era incerto. Duas correções precisam das duas coisas.

Quando duas mensagens se sobrepõem, a claramente mais forte é recebida.

`AcceptBad` entrega também o que a paridade recusa, marcado `Bad`. Quase tudo é ruído que parece aeronave inexistente,
portanto serve só para experimentos.

## Ganho automático

`Adaptive` define como o `GainAuto` funciona, com uma medida por segundo dos níveis que o receptor já tem:

- **Faixa** (`Range`, ligado em `DefaultAdaptive`): o maior ganho cujo ruído fica 30 dB abaixo do fundo de escala. Com mais
  ganho o ruído ocupa o espaço das mensagens fortes, com menos as fracas somem no ruído do conversor. Se o ruído aumentar
  depois, o ganho diminui; os maiores são tentados de novo após cinco minutos, e a cada hora.
- **Rajadas** (`Burst`, desligado): muitos trechos fortes que não dão mensagem significam aeronaves tão próximas que
  saturam o receptor; o ganho desce um passo por vez e volta depois de um minuto quieto.

Limites (`MinDB`, `MaxDB`), esperas, suavização e limiares podem ser alterados.

## Sensibilidade

Parcela das mensagens simuladas que foi recebida, com `Fix: 1`, pela potência de pico dos pulsos sobre o ruído na banda
amostrada (`go test -v -run Sensitivity ./adsb`):

| Sinal/ruído | 2,4 MS/s | 2,0 MS/s |
|---|---|---|
| 10 dB | 34 % | |
| 12 dB | 82 % | 31 % |
| 15 dB | 99 % | 73 % |
| 20 dB | 100 % | 99 % |

Em 2,0 MS/s um pulso dura exatamente uma amostra; quando cai entre duas, perde metade do contraste.

## CPU

Tempo de processador por segundo de sinal a 2,4 MS/s, com correção de um bit, de um núcleo: em um Raspberry Pi 4 fixo em
1,5 GHz 2,2 % com a faixa quieta, 3,1 % com 1500 mensagens por segundo, 4,8 % com 5000; em um Raspberry Pi 3 fixo em
1,2 GHz 4,0 %, 5,4 % e 9,5 %. Em um processador de mesa de 2017 fica abaixo de 1 % em todos os casos. Tudo que passa por
cada amostra ou por cada bit tem kernel NEON (arm64) e SSE2 (amd64).
