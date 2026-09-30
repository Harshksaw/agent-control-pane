package heartbeat

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRunSendsIncreasingSequence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var got []uint64
	err := Run(ctx, time.Millisecond, func(_ context.Context, seq uint64) error {
		got = append(got, seq)
		if len(got) == 3 {
			cancel()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, seq := range got {
		if seq != uint64(i+1) {
			t.Fatalf("sequence = %v", got)
		}
	}
}

func TestRunStopsOnSendError(t *testing.T) {
	boom := errors.New("boom")
	err := Run(context.Background(), time.Millisecond, func(context.Context, uint64) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}
