# Building and testing

[← README](../../README.md) · *[Português](../pt/compilacao.md)*

Supported targets: `linux/amd64`, `linux/arm64`, `windows/amd64`, `darwin/amd64`, `darwin/arm64`.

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

SIMD kernels are written in Go assembly: SSE2 and AVX2 on amd64, NEON on arm64, selected at start-up.
The `purego` build tag disables them. Hardware tests accept `FD_RTLSDR_LIB` and `FD_RTLSDR_SERIAL`.
