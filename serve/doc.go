// Package serve publishes the IQ of a dongle that this program already holds to
// other programs over the network, as one more consumer of a share.Hub: the
// slow or absent client never holds the producer back (the hub counts the blocks
// it drops). The servers are off unless the host application starts them, listen
// only where it says, and are read-only by default: a client cannot retune or
// change the gain of a dongle somebody is using.
package serve
