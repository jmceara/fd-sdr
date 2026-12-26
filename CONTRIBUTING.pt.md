# Como contribuir

*[English](CONTRIBUTING.md)*

Estas regras mantêm o código padronizado. Valem para qualquer mudança, de qualquer pessoa e com qualquer
ferramenta.

## Antes de enviar uma mudança

```
go vet -copylocks=false ./...
go run ./internal/dev test
go run ./internal/dev race           # precisa de um compilador C
gofmt -l .                           # não deve listar nada
```

O executor avança o número de build: faça commit de `version/build.num` junto com a alteração (veja
[docs/pt/compilacao.md](docs/pt/compilacao.md#versão-e-número-de-build)).

Tudo precisa passar. Uma corrida de dados é um defeito a corrigir, nunca a esconder.

## Código

- Go, versão estável atual. Builds de produção usam `CGO_ENABLED=0`: sem cgo. Bibliotecas nativas são
  carregadas em tempo de execução.
- Somente plataformas de 64 bits.
- Erros são retornados com contexto; sem panic em caminhos de produção; recupere nas fronteiras de
  goroutine.
- Toda goroutine tem dono e termina por um `context.Context`. Sem vazamentos: o programa roda por semanas.
- Caminhos quentes não alocam memória; meça antes de otimizar e mantenha o benchmark.
- Pacotes planos com uma responsabilidade, sem ciclos de importação, comentário em todo símbolo exportado.

## Esta biblioteca

- As interfaces públicas ficam em `driver`: um `Device` entrega `Block`s a um `Sink` que **nunca bloqueia**.
- Drivers retornam `driver.ErrBusy`, `ErrNotFound`, `ErrLost` ou um erro `ErrUnavailable`; biblioteca
  ausente nunca causa panic.
- Todo kernel SIMD tem uma versão genérica em Go e um teste que prova que as duas dão o mesmo resultado.
- Leia `docs/pt/drivers.md` antes de chamar uma função nativa: lá estão as regras de chamada.

## Logotipo e ícones

O logotipo, os ícones, a cor e o arquivo a usar em cada lugar, agora e no futuro, estão em [branding/README.pt.md](branding/README.pt.md). Leia antes de pôr ou trocar qualquer imagem que identifique o programa: executável, página, instalador, pacote, documento, imagem social. Copie o arquivo indicado ali, nunca desenhe ou redimensione outro, e atualize a tabela na mesma mudança.

## Ícone e versão no Windows
Os executáveis Windows de `cmd/sdrprobe`, `cmd/iqrec` e `cmd/adsbprobe` levam um ícone e um recurso VERSIONINFO. Cada comando tem `winres/icon.ico` e `winres/versioninfo.json` (nome, descrição, empresa) e um `resource_windows_amd64.syso` gerado e commitado, que o linker do Go embute; ninguém precisa de ferramenta para compilar. `go run ./internal/dev build` regera o `.syso` com o número atual de `version/` quando o `goversioninfo` está instalado (`go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@latest`); commite o resultado junto com o número do build. Para trocar o ícone, copie `branding/app/app.ico` por cima de `winres/icon.ico` e recompile.

## Testes

- Toda funcionalidade vem com testes; toda correção vem com um teste de regressão.
- Testes são determinísticos (sem `time.Sleep` como sincronização, sem portas fixas) e limpam o que criam.
  Testes com hardware ficam atrás da tag de build `hw`.
- Diretório temporário vem de `testtmp.Dir(t)` (`internal/testtmp`), nunca de `t.TempDir()` direto: no Windows um
  filtro de antivírus pode segurar um arquivo apagado por um instante e a limpeza do `t.TempDir` falha. Um teste de
  guarda confere.

## Licenças

- O projeto é Apache-2.0. **Nunca copie, porte ou derive código de software GPL, LGPL, AGPL ou outro
  copyleft** (isso inclui dump1090, readsb e RTLSDR-Airband). Implemente a partir de especificações
  públicas e cite-as.
- Leia o arquivo de licença de uma dependência nova antes de adicioná-la (MIT, BSD, Apache-2.0 e ISC são
  aceitas) e registre-a em `THIRD_PARTY_NOTICES.md`.
- Arquivos portados mantêm o comentário de procedência.

## Arquivos

- UTF-8 sem BOM e fim de linha LF (`.ps1`, `.bat` e `.cmd` usam CRLF e somente ASCII).
- Não envie binários, gravações, capturas IQ, segredos, dados reais de estações ou informações pessoais.
- O repositório é autossuficiente: sem referências a projetos privados, documentos internos ou máquinas
  pessoais (`internal/repoguard` verifica).

## Documentação

Mudança de comportamento, opção ou API atualiza a documentação na mesma mudança. O inglês é a referência
(`docs/en/`); mantenha a versão em português (`docs/pt/`) em dia.

**O README público faz parte do produto.** Toda mudança que afete o usuário ou o conteúdo que o README descreve (recursos, opções, requisitos, instalação, hardware suportado, capturas de tela, nomes, links) deve atualizar `README.md` e `README.pt.md` na mesma mudança, para que estejam sempre atuais. Mudança que altera um README sem o outro está incompleta.

## Commits

Pequenos e focados, um assunto cada, com uma mensagem que diga o que mudou e por quê.
