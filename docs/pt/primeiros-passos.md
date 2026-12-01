# Primeiros passos

[← README](../../README.pt.md) · *[English](../en/getting-started.md)*

## Requisitos

- Go 1.25 ou mais novo, sistema de 64 bits.
- Para hardware real, a biblioteca do fabricante do receptor: veja [drivers](drivers.md). Testes,
  `rtl_tcp` e arquivos IQ não precisam de nada.

## Usar a biblioteca em um programa

Enquanto não houver versões publicadas, clone este repositório ao lado do seu projeto e aponte o módulo
para ele:

```
require git.jonis.com.br/jmaurin/fd-sdr v0.0.0
replace git.jonis.com.br/jmaurin/fd-sdr => ../fd-sdr
```

## Primeiras amostras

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

## Regras de um Sink

- `Push` roda na thread do driver. Passe o bloco para a sua goroutine por uma fila limitada; se a fila
  estiver cheia, descarte-o (`Pool.Drop`). A falha aparece em `Block.Seq`.
- Chame `Release` exatamente uma vez para cada bloco que você mantiver.
- Um bloco com `Retuned` foi capturado enquanto o sintonizador se estabilizava: descarte-o.

## Vários receptores

O pacote `device` lista os receptores de todos os drivers, entrega cada um a um único dono (`Claim`), não
toca nas unidades usadas por outros programas (`SetExternal`), reabre a unidade que some e avisa as
mudanças por `Subscribe`.
