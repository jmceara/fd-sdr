# Compilação e testes

[← README](../../README.pt.md) · *[English](../en/building.md)*

Alvos suportados: `linux/amd64`, `linux/arm64`, `windows/amd64`, `darwin/amd64`, `darwin/arm64`.

```bash
go build ./...
go test ./...
CGO_ENABLED=1 go test -race ./...            # needs gcc or clang
go test -tags purego ./dsp/...               # Go-only kernels
go test -bench . -benchmem ./dsp/... ./channelizer
go test -tags hw -run HW ./driver/rtlsdr/    # needs a free receiver
```

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/sdrprobe
```

Os kernels SIMD são escritos em assembly do Go: SSE2 e AVX2 em amd64, NEON em arm64, escolhidos na
partida. A tag de build `purego` os desliga. Os testes com hardware aceitam `FD_RTLSDR_LIB` e
`FD_RTLSDR_SERIAL`.

## Versão e número de build

A versão é `MAJOR.MINOR.PATCH.BUILD` (por exemplo `0.1.0.42`). `version/VERSION` guarda os três
primeiros números e é editado à mão. `version/build.num` guarda o número do build. **Os dois são
versionados no git**, assim todas as máquinas continuam a mesma sequência, e os dois são embutidos em
todo binário.

Todo build de desenvolvimento e toda execução de testes contam. Use o executor do módulo, que funciona
igual no Windows, Linux, macOS e Raspberry Pi e avança o número uma vez por chamada:

```bash
go run ./internal/dev test
go run ./internal/dev race
go run ./internal/dev build
```

Os alvos do `make` chamam o mesmo executor. Um `go build` ou `go test` direto mostra o número atual,
mas não o avança.

Faça commit de `version/build.num` junto com a sua alteração. Se dois branches ou máquinas o
avançaram, resolva o conflito ficando com o número **maior**.
