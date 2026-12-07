# Third-party notices

| Module | Licence | Use |
|---|---|---|
| `github.com/ebitengine/purego` | Apache-2.0 | calling native libraries without cgo |
| `golang.org/x/sys` | BSD-3-Clause | operating system calls |
| `gonum.org/v1/gonum` | BSD-3-Clause | reference implementation in benchmarks and tests |

Licence texts are in each module's repository (`go mod download`, then see its `LICENSE` file).

## Libraries loaded at run time (not included, not linked)

| Library | Licence | Where it comes from |
|---|---|---|
| librtlsdr (RTL-SDR Blog or osmocom) | GPL-2.0-or-later | installed by the user |
| libairspy | BSD-3-Clause | installed by the user |
| libairspyhf (the library; its `tools/` programs are GPL and are not used) | BSD-3-Clause | installed by the user |
| SoapySDR and its modules | BSL-1.0 (modules vary) | installed by the user |

No code of these libraries is part of this repository. If you redistribute them together with a program
built on this library, check what their licences require of you.
