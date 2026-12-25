# Third-party notices

| Module | Licence | Use |
|---|---|---|
| `github.com/ebitengine/purego` | Apache-2.0 | calling native libraries without cgo |
| `golang.org/x/sys` | BSD-3-Clause | operating system calls |
| `gonum.org/v1/gonum` | BSD-3-Clause | reference implementation in benchmarks and tests |

Licence texts are in each module's repository (`go mod download`, then see its `LICENSE` file).

## Network protocols implemented

The rtl_tcp, SpyServer and SDR++ server clients are written from facts of those programs' network interfaces
(message numbers, field widths, message order). They contain no code of those programs; the servers are separate
programs reached over TCP. SDR++ (GPL-3.0) publishes no protocol specification: the facts were taken from a pinned
revision of its source as interface knowledge only, and the client follows that revision.

The KiwiSDR client is written from public descriptions of the server's messages and from permissively licensed
clients, read for interface facts only: go-kiwisdr-client, sdrainer, multi-coherent-kiwisdr and @fourscore/sdr
(all MIT). It contains no code of those projects, of the KiwiSDR server or of kiwiclient (GPL).

## Libraries loaded at run time (not included, not linked)

| Library | Licence | Where it comes from |
|---|---|---|
| librtlsdr (RTL-SDR Blog or osmocom) | GPL-2.0-or-later | installed by the user |
| libairspy | BSD-3-Clause | installed by the user |
| libairspyhf (the library; its `tools/` programs are GPL and are not used) | BSD-3-Clause | installed by the user |
| SoapySDR and its modules | BSL-1.0 (modules vary) | installed by the user |

No code of these libraries is part of this repository. If you redistribute them together with a program
built on this library, check what their licences require of you.
