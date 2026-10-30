// Package native reads the AI usage the agents on this machine have caused
// from the files they write themselves, inside ro-worker (D-058, spec
// docs/superpowers/specs/2026-10-30-native-usage-reader-design.md).
//
// Each line is decoded into a struct that holds only usage fields, so message
// text, paths and project names are never kept. Nothing here parses an
// agent's terminal output.
package native

import (
	"bufio"
	"errors"
	"io"
)

// MaxLine is the longest line read, newline excluded. A longer one is
// skipped whole and counted (spec §4).
const MaxLine = 8 << 20

// chunk is how much is read from a file at a time.
const chunk = 64 << 10

// scanLines calls fn with each complete line of r, without its newline, and
// returns how many bytes those lines took, newlines included: where a later
// read of the same file continues. A last line with no newline is left for
// that later read, since the agent may still be writing it. A line longer
// than maxLine is skipped whole, without more than maxLine of it in memory,
// and counted in tooLong. fn must not keep the slice.
func scanLines(r io.Reader, maxLine int, fn func([]byte)) (consumed int64, tooLong int, err error) {
	br := bufio.NewReaderSize(r, chunk)
	var line []byte
	var pending int64 // bytes of the line being read, not yet complete
	skipping := false
	for {
		frag, err := br.ReadSlice('\n')
		complete := err == nil
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				return consumed, tooLong, nil
			}
			return consumed, tooLong, err
		}
		pending += int64(len(frag))
		if !skipping {
			n := len(line) + len(frag)
			if complete {
				n-- // the newline
			}
			if n > maxLine {
				skipping, line = true, line[:0]
			} else {
				line = append(line, frag...)
			}
		}
		if !complete {
			continue
		}
		consumed, pending = consumed+pending, 0
		if skipping {
			tooLong++
			skipping = false
		} else {
			fn(line[:len(line)-1])
		}
		line = line[:0]
	}
}
