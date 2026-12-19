# Servir um dongle a outros programas

*[English](../en/serve.md)*

O pacote `serve` publica o IQ de um dongle que este programa já mantém aberto, como mais um consumidor de um
`share.Hub`. É uma biblioteca: o aplicativo hospedeiro decide se o inicia, onde escuta e quem pode conectar.

## Servidor rtl_tcp (`serve.RTLTCP`)

Fala o protocolo público do rtl_tcp: saudação de 12 bytes (`RTL0`, tipo de sintonizador, número de ganhos) e depois IQ
de 8 bits sem sinal. Blocos em 16 bits ou ponto flutuante são convertidos. Clientes como SDR++, GQRX ou outro receptor
podem conectar.

- **Desligado até ser iniciado**, e **nada é permitido** até `Allow` listar as faixas de endereço que podem conectar.
- `MaxClients` (padrão 2) limita as conexões. A 2,4 MS/s o fluxo é de cerca de 38 Mbit/s por cliente.
- **Somente leitura por padrão**: os comandos de 5 bytes (frequência, ganho, taxa...) são lidos e ignorados, e contados em
  `Stats().IgnoredCmds`, porque o dongle é de quem o está usando. `OnCommand` deixa o hospedeiro decidir de outro modo.
- Um cliente lento nunca segura o produtor: sua fila descarta blocos (contados) e o cliente que não recebe dados por
  `WriteTimeout` (5 s) é fechado.

## Servidor SpyServer (`serve.SpyServer`)

As mesmas regras (desligado até ser iniciado, ninguém permitido até `Allow` dizer, `MaxClients`, clientes lentos
descartados) com o protocolo SpyServer. Envia IQ de 8 bits sem sinal na taxa e no centro do dongle, tirados do primeiro
bloco, e anuncia que o cliente não pode controlar o receptor; a decimação do servidor original não é oferecida, então o
cliente vê uma só taxa.

Os dois servidores são testados em loopback com os clientes desta biblioteca. O receptor de aeronáutica (airband) e o de
datalink têm um bloco `serve` que os liga (veja os documentos de configuração deles). Num Raspberry Pi 4 com oito canais
airband, um cliente recebendo o fluxo rtl_tcp inteiro de 2,048 MS/s custou cerca de 1 ponto de um núcleo, sem perda de blocos.
