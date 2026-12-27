package fake

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

type blocks struct{ left int }

func (b *blocks) Fill(dst []complex64) (int, error) {
	if b.left <= 0 {
		return 0, io.EOF
	}
	n := len(dst)
	if n > b.left {
		n = b.left
	}
	for i := 0; i < n; i++ {
		dst[i] = complex(float32(i), 0)
	}
	b.left -= n
	return n, nil
}

func TestTxRecordsWhatItIsGivenAndCountsCalls(t *testing.T) {
	tx := NewTx(TxConfig{})
	var _ driver.Transmitter = tx
	if tx.Calls() != 0 {
		t.Fatal("a new transmitter has been called")
	}
	_ = tx.SetTxCenter(7_040_000)
	_ = tx.SetTxRate(1_000_000)
	_ = tx.SetTxGain(-20)
	if err := tx.StartTx(context.Background(), &blocks{left: 5000}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tx.TxDone():
	case <-time.After(5 * time.Second):
		t.Fatal("did not end")
	}
	if got := len(tx.Recorded()); got != 5000 {
		t.Errorf("recorded %d", got)
	}
	if tx.Calls() != 4 {
		t.Errorf("calls %d", tx.Calls())
	}
	if err := tx.StartTx(context.Background(), &blocks{left: 10}); err != nil {
		t.Errorf("restart after the end: %v", err)
	}
	_ = tx.StopTx()
}

func TestTxRefusesASecondStartWhileRunning(t *testing.T) {
	tx := NewTx(TxConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tx.StartTx(ctx, &blocks{left: 1 << 40}); err != nil {
		t.Fatal(err)
	}
	if err := tx.StartTx(ctx, &blocks{left: 1}); err != driver.ErrBusy {
		t.Errorf("second start: %v", err)
	}
	_ = tx.StopTx()
}
