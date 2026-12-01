# Getting started

[← README](../../README.md) · *[Português](../pt/primeiros-passos.md)*

## Requirements

- Go 1.25 or newer, 64-bit system.
- For real hardware, the vendor library of your receiver: see [drivers](drivers.md). Tests, `rtl_tcp`
  and IQ files need nothing.

## Add the library to a program

Until versions are published, clone this repository next to your project and point the module to it:

```
require git.jonis.com.br/jmaurin/fd-sdr v0.0.0
replace git.jonis.com.br/jmaurin/fd-sdr => ../fd-sdr
```

## First samples

```go
package main

import (
	"context"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
	"git.jonis.com.br/jmaurin/fd-sdr/driver/rtlsdr"
)

// counter is a Sink. Push must never block, and the sink releases every block.
type counter struct{ bytes atomic.Int64 }

func (c *counter) Push(b *driver.Block) {
	c.bytes.Add(int64(len(b.Samples)))
	b.Release()
}

func main() {
	dev, err := rtlsdr.Open(rtlsdr.Options{}) // first unit, 2.048 MS/s
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()
	if err := dev.SetCenter(125_000_000); err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var sink counter
	if err := dev.Start(ctx, &sink); err != nil {
		log.Fatal(err)
	}
	<-ctx.Done()
	fmt.Println("bytes received:", sink.bytes.Load())
}
```

## The rules of a Sink

- `Push` runs on the driver's thread. Hand the block to your own goroutine through a bounded queue; if the
  queue is full, drop it (`Pool.Drop`). The gap shows in `Block.Seq`.
- Call `Release` exactly once for every block you keep.
- A block with `Retuned` set was captured while the tuner was settling: discard it.

## Several receivers

The `device` package lists the receivers of every driver, gives each one to a single owner (`Claim`),
keeps units used by other programs untouched (`SetExternal`), reopens a unit that disappears, and
reports changes through `Subscribe`.
