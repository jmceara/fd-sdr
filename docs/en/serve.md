# Serving a dongle to other programs

*[Português](../pt/serve.md)*

Package `serve` publishes the IQ of a dongle this program already holds, as one more consumer of a `share.Hub`. It is a
library: the host application decides whether to start it, where it listens and who may connect.

## rtl_tcp server (`serve.RTLTCP`)

It speaks the public rtl_tcp protocol: a 12-byte greeting (`RTL0`, tuner type, gain count) and then unsigned 8-bit IQ.
Blocks in 16-bit or float format are converted. Clients such as SDR++, GQRX or another receiver can connect.

- **Off unless started**, and **nothing is allowed** until `Allow` lists the address ranges that may connect.
- `MaxClients` (default 2) bounds the connections. At 2.4 MS/s the stream is about 38 Mbit/s per client.
- **Read-only by default**: the 5-byte commands (frequency, gain, sample rate...) are read and ignored, and counted in
  `Stats().IgnoredCmds`, because the dongle belongs to whoever uses it. `OnCommand` lets the host decide otherwise.
- A slow client never holds the producer back: its queue drops blocks (counted) and a client that does not take data
  for `WriteTimeout` (5 s) is closed.

## SpyServer server (`serve.SpyServer`)

The same rules (off unless started, nobody allowed until `Allow` says so, `MaxClients`, slow clients dropped) with the
SpyServer protocol. It streams unsigned 8-bit IQ at the rate and centre of the dongle, taken from the first block, and
announces that the client cannot control the receiver; the decimation of the original server is not offered, so the
client sees one rate.

Both servers are tested on loopback with this library's own clients. The airband receiver and the datalink receiver have a
`serve` block that starts them (see their configuration documents). On a Raspberry Pi 4 with eight airband channels, one
client taking the full 2.048 MS/s rtl_tcp stream added about 1 point of one core and no lost blocks.
