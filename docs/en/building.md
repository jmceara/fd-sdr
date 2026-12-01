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

## Version and build number

The version is `MAJOR.MINOR.PATCH.BUILD` (for example `0.1.0.42`). `version/VERSION` holds the first
three numbers and is edited by hand. `version/build.num` holds the build number. **Both are
committed**, so every machine continues the same sequence, and both are embedded in every binary.

Every development build and every test run counts. Use the module's runner, which works the same on
Windows, Linux, macOS and Raspberry Pi, and advances the number once per invocation:

```bash
go run ./internal/dev test
go run ./internal/dev race
go run ./internal/dev build
```

`make` targets call the same runner. A plain `go build` or `go test` reports the current number but
does not advance it.

Commit `version/build.num` together with your change. If two branches or machines advanced it, resolve
the conflict by keeping the **larger** number.
