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
