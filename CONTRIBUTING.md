# Contributing

*[Português](CONTRIBUTING.pt.md)*

These rules keep the code consistent. They apply to every change, by anyone and with any tool.

## Before sending a change

```
go vet -copylocks=false ./...
go run ./internal/dev test
go run ./internal/dev race           # needs a C compiler
gofmt -l .                           # must print nothing
```

The runner advances the build number: commit `version/build.num` with your change (see
[docs/en/building.md](docs/en/building.md#version-and-build-number)).

All of them must pass. A data race is a bug to fix, never to silence.

## Code

- Go, current stable release. Production builds use `CGO_ENABLED=0`: no cgo. Native libraries are
  loaded at run time.
- 64-bit platforms only.
- Errors are returned and wrapped with context; no panics on production paths; recover at goroutine
  boundaries.
- Goroutines have an owner and end with a `context.Context`. No leaks: the software runs for weeks.
- Hot paths do not allocate; measure before optimising and keep the benchmark.
- Flat packages with one responsibility, no import cycles, a doc comment on every exported symbol.

## This library

- The public interfaces are in `driver`: a `Device` delivers `Block`s to a `Sink` that **never blocks**.
- Drivers return `driver.ErrBusy`, `ErrNotFound`, `ErrLost` or an `ErrUnavailable` error; a missing
  library is never a panic.
- Every SIMD kernel has a generic Go twin and a test proving both give the same result.
- Read `docs/en/drivers.md` before calling a native function: it lists the calling rules.

## Logo and icons

The logo, the icons, the colour and the file to use in each place, now and in the future, are in [branding/README.md](branding/README.md). Read it before adding or changing any picture that identifies the program: an executable, a page, an installer, a package, a document, a social image. Copy the file it names, never draw or resize another one, and update its table in the same change.

## Windows icon and version
The Windows executables of `cmd/sdrprobe`, `cmd/iqrec` and `cmd/adsbprobe` carry an icon and a VERSIONINFO resource. Each command has `winres/icon.ico` and `winres/versioninfo.json` (name, description, company) and a generated, committed `resource_windows_amd64.syso` that the Go linker embeds, so nobody needs a tool to build. `go run ./internal/dev build` regenerates the `.syso` with the current `version/` number when `goversioninfo` is installed (`go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@latest`); commit the result with the build number. To change the icon, copy `branding/app/app.ico` over `winres/icon.ico` and rebuild.

## Tests

- Every feature ships with tests; a bug fix ships with a regression test.
- Tests are deterministic (no `time.Sleep` as synchronisation, no fixed ports) and clean up after
  themselves. Hardware tests live behind the `hw` build tag.
- A temporary directory comes from `testtmp.Dir(t)` (`internal/testtmp`), never `t.TempDir()` directly: on
  Windows an antivirus filter can hold a deleted file for a moment and `t.TempDir`'s cleanup then fails. A guard
  test checks it.

## Licences

- This project is Apache-2.0. **Never copy, port or derive code from GPL, LGPL, AGPL or other copyleft
  software** (this includes dump1090, readsb and RTLSDR-Airband). Implement from public specifications
  and cite them.
- Check the licence file of a new dependency before adding it (MIT, BSD, Apache-2.0, ISC are fine) and
  record it in `THIRD_PARTY_NOTICES.md`.
- Ported files keep their provenance comment.

## Files

- UTF-8 without BOM and LF line endings (`.ps1`, `.bat` and `.cmd` use CRLF and ASCII only).
- Do not commit binaries, recordings, IQ captures, secrets, real station data or personal information.
- Keep the repository self-contained: no references to private projects, internal documents or personal
  machines (`internal/repoguard` checks this).

## Documentation

A change in behaviour, options or API updates the documentation in the same change. English is the
reference language (`docs/en/`); keep the Portuguese version (`docs/pt/`) in step.

**The public README is part of the product.** Any change that affects users or the content the README describes (features, options, requirements, installation, supported hardware, screenshots, names, links) must update `README.md` and `README.pt.md` in the same change, so they are always current. A change that touches either README without the other is incomplete.

## Commits

Small and focused, one subject each, with a message that says what changed and why.
