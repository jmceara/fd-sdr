package adsb

// addressTTL is how long an address stays known after its last intact
// squitter, in ticks (60 s).
const addressTTL = 60 * TicksPerSecond

// addresses remembers which aircraft were heard lately. The surveillance
// replies carry their address xored with the parity (Annex 10 Vol. IV
// §3.1.2.3.3.2): any noise yields an address, so such a frame is believed
// only when the same address proved itself with a squitter whose parity is
// intact. Fixed size, no allocation: buckets of four, the oldest entry goes.
type addresses struct {
	slot [1024][4]struct {
		addr uint32
		seen uint64 // tick+1; 0 = empty
	}
}

func bucketOf(addr uint32) uint32 { return addr * 0x9E3779B1 >> 22 }

func (a *addresses) add(addr uint32, now uint64) {
	b := &a.slot[bucketOf(addr)]
	old := 0
	for i := range b {
		if b[i].seen != 0 && b[i].addr == addr {
			old = i
			break
		}
		if b[i].seen < b[old].seen {
			old = i
		}
	}
	b[old].addr, b[old].seen = addr, now+1
}

func (a *addresses) known(addr uint32, now uint64) bool {
	b := &a.slot[bucketOf(addr)]
	for i := range b {
		if b[i].addr == addr && b[i].seen != 0 && now < b[i].seen+addressTTL {
			return true
		}
	}
	return false
}
