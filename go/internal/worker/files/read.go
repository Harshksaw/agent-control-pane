package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// read answers a ReadFile: a regular file's first bytes, or nothing for a
// binary file.
func (s *Service) read(path string, allowSensitive bool) result {
	resolved, err := s.cfg.Roots.ResolvePath(path)
	if err != nil {
		return failure(codeFor(err))
	}
	// resolved has no symlinks left, so Lstat sees the file itself. Checking
	// first keeps a fifo or a device from being opened at all.
	fi, err := s.lstatResolved(resolved)
	if err != nil {
		return failure(codeFor(err))
	}
	if !fi.Mode().IsRegular() {
		return failure(codeFor(errNotFile))
	}
	// The name asked for and the name it resolves to: a link called notes
	// that points at .env is as sensitive as .env.
	if !allowSensitive && (Sensitive(filepath.Base(path)) || Sensitive(filepath.Base(resolved))) {
		return failure(workerv1.FilesError_CODE_SENSITIVE, "this file may hold passwords or keys; showing it needs the owner's confirmation")
	}
	if s.readHook != nil {
		s.readHook()
	}
	if s.openHook != nil {
		s.openHook(resolved)
	}
	f, err := openNoBlock(resolved)
	if err != nil {
		return failure(codeFor(swapped(resolved, err)))
	}
	defer f.Close()
	// What was opened decides, in case the file was swapped since.
	if fi, err = f.Stat(); err != nil {
		return failure(codeFor(err))
	}
	if !fi.Mode().IsRegular() {
		return failure(codeFor(errNotFile))
	}

	content := &workerv1.FileContent{Path: resolved, Size: uint64(max(fi.Size(), 0))}
	head := make([]byte, BinaryCheckBytes)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return failure(codeFor(err))
	}
	data := head[:n]
	if bytes.IndexByte(data, 0) >= 0 {
		content.Binary, data = true, nil
	} else {
		// One byte past the cap tells a file that is larger from one that
		// is exactly the cap.
		limit := s.cfg.MaxPreviewBytes
		rest, err := io.ReadAll(io.LimitReader(f, int64(limit+1-n)))
		if err != nil {
			return failure(codeFor(err))
		}
		data = append(data, rest...)
		if len(data) > limit {
			content.Truncated, data = true, data[:limit]
		}
	}
	sum := sha256.Sum256(data)
	content.Data, content.Sha256 = data, hex.EncodeToString(sum[:])
	return result{content: content}
}
