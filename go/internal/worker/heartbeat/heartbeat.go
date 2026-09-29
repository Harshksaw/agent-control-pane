// Package heartbeat drives the worker's periodic liveness signal.
package heartbeat

import (
	"context"
	"time"
)

// Send transmits heartbeat number seq.
type Send func(ctx context.Context, seq uint64) error

// Run calls send every interval with sequence numbers 1, 2, 3, ... until ctx
// ends (returning nil) or send fails (returning its error).
func Run(ctx context.Context, interval time.Duration, send Send) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			seq++
			if err := send(ctx, seq); err != nil {
				return err
			}
		}
	}
}
