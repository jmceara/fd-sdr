# Renomear um dongle (a identidade no EEPROM)

[← README](../../README.pt.md) · *[English](../en/eeprom.md)*

O pacote `eeprom` muda a identidade que um dongle RTL-SDR anuncia no USB: o **número de série** e, se quiser, os textos de
**fabricante** e **produto**. Dongles idênticos saem de fábrica com o mesmo serial (quase sempre `00000001`); então um programa
a quem se diz "use o dongle 00000001" não sabe qual dos dois é. Um serial único é a única identidade que sobrevive a trocar o
cabo de porta USB, e é como os aplicativos feitos sobre esta biblioteca ficam sabendo qual dongle usar.

A biblioteca nunca altera o dongle sozinha: ela executa o programa externo **`rtl_eeprom`** (parte da librtlsdr, GPL, usado só
como processo separado) quando o aplicativo pede.

## Os riscos, sem rodeios

- Isto **grava o EEPROM do próprio dongle**, não uma configuração deste computador. Uma gravação errada ou interrompida pode
  deixar o dongle com identidade errada ou, no pior caso, que nenhum programa reconhece.
- O serial novo só aparece depois de **desconectar e conectar o dongle de novo**.
- Outros programas configurados com o serial antigo deixam de achar o dongle.
- Não há desfazer, a não ser gravar os valores antigos. A biblioteca salva o EEPROM inteiro num arquivo antes e informa o comando
  que o restaura (`rtl_eeprom -d N -w arquivo`).

## Proteções (impostas pelo pacote, não pela interface)

1. **A ferramenta precisa existir.** `eeprom.Find` procura no `PATH`, ao lado do programa e nos lugares usuais (Windows: pastas
   chamadas `rtl-sdr…` na raiz do disco, Program Files, no perfil do usuário e em Downloads; Linux: `/usr/local/bin`,
   `/opt/rtl-sdr/bin`, `~/.local/bin`). Sem ela, `Check` e `Apply` falham com `ErrNoTool` e `Status` traz a dica de instalação do
   sistema (`sudo apt install rtl-sdr`, o zip do Osmocom ou do RTL-SDR Blog no Windows, `brew install librtlsdr`).
2. **O dongle precisa estar livre.** `Service.Check` recusa quando módulos do próprio aplicativo o seguram, quando roda um programa
   conhecido por segurar dongles (dump1090, readsb, rtl_*, SDR++, …; no Linux lê `/proc`, no Windows `tasklist`) ou quando o dongle
   não abre com o driver desta biblioteca. Se quem segura é um módulo do aplicativo, ele pode pará-lo quando a pessoa concorda
   (`CheckRequest.Release`).
3. **Uma ficha e uma confirmação digitada.** `Check` devolve uma ficha de uso único (5 minutos) só quando o dongle está livre;
   `Apply` exige a ficha e a confirmação da pessoa, que deve ser igual ao serial que o dongle terá. O teste de livre roda de
   novo logo antes da gravação.
4. **Cópia, gravação mínima, releitura.** O EEPROM inteiro vai para `<Dir>/eeprom-<hora>-<serial>-dev<N>.bin` (`rtl_eeprom -r`);
   só os campos que mudam são gravados; o EEPROM é lido de novo e comparado. `-g`, `-w` e `-b` do `rtl_eeprom` nunca são usados.
5. **Serial repetido não**, entre os dongles conectados (maiúsculas e minúsculas contam como iguais), e serial de **1 a 8 letras ou
   dígitos**. Fabricante e produto: 1 a 24 letras, dígitos, espaços, pontos, hifens ou sublinhados. O EEPROM comporta mais, mas
   estes valores são aceitos por todo programa que lista dongles e não se confundem com opção de linha de comando.
6. **A lista precisa ainda bater.** O dongle naquele índice da biblioteca precisa ainda ter o serial que a pessoa viu, tanto na lista
   do aplicativo quanto na leitura do EEPROM; senão nada é gravado.

## Usando num aplicativo

```go
svc := &eeprom.Service{
    Dir:   "/var/lib/app/eeprom-backup",
    Units: func() []eeprom.Unit { /* as unidades RTL-SDR do seu gerenciador, com Owner/Ours/External */ },
    Rescan: func(ctx context.Context) { manager.Discover(ctx) },
    Release: func(ctx context.Context, u eeprom.Unit) error { /* pare o seu módulo que o segura */ },
    OnRenamed: func(oldSerial, newSerial string) []string { /* aponte a configuração para o serial novo */ },
}
mux.Handle("/api/devices/identity/", http.StripPrefix("/api/devices/identity", svc.Handler()))
```

O handler serve `GET /status`, `POST /check`, `POST /apply` e `POST /verify`; os erros são `{"error": código, "message": texto}`.
Ele não autentica: monte-o atrás do seu login. `OnRenamed` roda quando o serial novo aparece depois de reconectar (`Verify`, ou
`Reconcile`, que o aplicativo chama ao listar os dongles); as renomeações pendentes ficam em `<Dir>/pending-renames.json` e
sobrevivem a um reinício.

## Testes

Os testes nunca tocam hardware: o `rtl_eeprom` é trocado por este mesmo binário de teste, executado de novo como falso (formato
da saída copiado de uma execução real), mais a injeção, no processo, da lista de processos e da tentativa de abrir.
