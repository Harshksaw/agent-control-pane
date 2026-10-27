package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestReadAFile(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "README.md")
	write(t, f, []byte("hello, world"))
	symlink(t, f, filepath.Join(root, "readme-link"))
	write(t, filepath.Join(workspace, "w.txt"), []byte("ws"))
	write(t, filepath.Join(root, "empty"), nil)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, tc := range []struct {
		path, resolved string
		data           string
	}{
		{f, f, "hello, world"},
		{filepath.Join(root, "readme-link"), f, "hello, world"},
		{filepath.Join(workspace, "w.txt"), filepath.Join(workspace, "w.txt"), "ws"},
		{filepath.Join(root, "empty"), filepath.Join(root, "empty"), ""},
	} {
		_, c, ferr := ask(t, s, p, readMsg(fmt.Sprintf("req_%d", i), tc.path, false))
		if ferr != nil {
			t.Fatalf("read %q: %v", tc.path, ferr)
		}
		if c.GetPath() != tc.resolved || string(c.GetData()) != tc.data || c.GetSize() != uint64(len(tc.data)) ||
			c.GetBinary() || c.GetTruncated() || c.GetSha256() != sum([]byte(tc.data)) {
			t.Errorf("read %q = path %q data %q size %d binary %v truncated %v sha %s", tc.path,
				c.GetPath(), c.GetData(), c.GetSize(), c.GetBinary(), c.GetTruncated(), c.GetSha256())
		}
	}
}

// A NUL in the first 8 KiB means binary: no data. One later is text.
func TestReadBinary(t *testing.T) {
	root, workspace := testTree(t)
	bin := append(bytes.Repeat([]byte("a"), BinaryCheckBytes-1), 0)
	late := append(bytes.Repeat([]byte("a"), BinaryCheckBytes), 0)
	write(t, filepath.Join(root, "bin"), bin)
	write(t, filepath.Join(root, "late"), late)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})

	_, c, _ := ask(t, s, p, readMsg("req_1", filepath.Join(root, "bin"), false))
	if !c.GetBinary() || len(c.GetData()) != 0 || c.GetSize() != uint64(len(bin)) || c.GetSha256() != sum(nil) {
		t.Fatalf("binary file: binary %v, %d bytes, size %d, sha %s", c.GetBinary(), len(c.GetData()), c.GetSize(), c.GetSha256())
	}
	_, c, _ = ask(t, s, p, readMsg("req_2", filepath.Join(root, "late"), false))
	if c.GetBinary() || !bytes.Equal(c.GetData(), late) {
		t.Fatalf("a NUL past 8 KiB: binary %v, %d bytes", c.GetBinary(), len(c.GetData()))
	}
}

// At most MaxPreviewBytes are sent, in parts within the frame budget; the
// hash covers the bytes sent; a file of exactly the cap is not truncated.
func TestReadTruncatesAtTheCap(t *testing.T) {
	root, workspace := testTree(t)
	big := make([]byte, MaxPreviewBytes+100)
	for i := range big {
		big[i] = 'a' + byte(i%26)
	}
	write(t, filepath.Join(root, "big"), big)
	write(t, filepath.Join(root, "exact"), big[:MaxPreviewBytes])
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})

	s.Handle(readMsg("req_1", filepath.Join(root, "big"), false))
	rs := p.wait(t, "req_1")
	_, c, _ := checkParts(t, rs)
	if !c.GetTruncated() || !bytes.Equal(c.GetData(), big[:MaxPreviewBytes]) || c.GetSize() != uint64(len(big)) || c.GetSha256() != sum(big[:MaxPreviewBytes]) {
		t.Fatalf("big file: truncated %v, %d bytes, size %d", c.GetTruncated(), len(c.GetData()), c.GetSize())
	}
	if len(rs) < 11 || len(rs) > 12 {
		t.Fatalf("a maximum preview came in %d parts, want about eleven", len(rs))
	}
	_, c, _ = ask(t, s, p, readMsg("req_2", filepath.Join(root, "exact"), false))
	if c.GetTruncated() || len(c.GetData()) != MaxPreviewBytes {
		t.Fatalf("file of exactly the cap: truncated %v, %d bytes", c.GetTruncated(), len(c.GetData()))
	}

	// A lower cap, below the binary check, still cuts at the cap.
	s2, p2 := newService(t, Config{Roots: roots(t, root, workspace), MaxPreviewBytes: 100})
	_, c, _ = ask(t, s2, p2, readMsg("req_3", filepath.Join(root, "big"), false))
	if !c.GetTruncated() || !bytes.Equal(c.GetData(), big[:100]) {
		t.Fatalf("cap of 100: truncated %v, %d bytes", c.GetTruncated(), len(c.GetData()))
	}
}

// A sensitive name, asked for or resolved to, needs allow_sensitive.
func TestReadSensitive(t *testing.T) {
	root, workspace := testTree(t)
	write(t, filepath.Join(root, ".env"), []byte("KEY=1"))
	write(t, filepath.Join(root, "server.KEY"), []byte("k"))
	symlink(t, filepath.Join(root, ".env"), filepath.Join(root, "notes"))
	write(t, filepath.Join(root, "safe"), []byte("s"))
	symlink(t, filepath.Join(root, "safe"), filepath.Join(root, "id_rsa"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, name := range []string{".env", "server.KEY", "notes", "id_rsa"} {
		path := filepath.Join(root, name)
		if _, _, ferr := ask(t, s, p, readMsg(fmt.Sprintf("req_%d_no", i), path, false)); ferr.GetCode() != workerv1.FilesError_CODE_SENSITIVE {
			t.Errorf("read %s without allow_sensitive = %v, want CODE_SENSITIVE", name, ferr)
		}
		if _, c, ferr := ask(t, s, p, readMsg(fmt.Sprintf("req_%d_yes", i), path, true)); ferr != nil || len(c.GetData()) == 0 {
			t.Errorf("read %s with allow_sensitive = %v", name, ferr)
		}
	}
}

func TestReadRefusals(t *testing.T) {
	root, workspace := testTree(t)
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	write(t, outside, []byte("o"))
	symlink(t, outside, filepath.Join(root, "out"))
	symlink(t, filepath.Join(root, "nowhere"), filepath.Join(root, "dangling"))
	symlink(t, filepath.Join(root, "loop"), filepath.Join(root, "loop"))
	mkdir(t, filepath.Join(root, "dir"))
	write(t, filepath.Join(root, "caf\xe9"), []byte("x"))
	write(t, filepath.Join(root, "new\nline"), []byte("x"))
	if err := syscall.Mkfifo(filepath.Join(root, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, tc := range []struct {
		path string
		want workerv1.FilesError_Code
	}{
		{filepath.Join(root, "missing"), workerv1.FilesError_CODE_NOT_FOUND},
		{filepath.Join(root, "dangling"), workerv1.FilesError_CODE_NOT_FOUND},
		{filepath.Join(root, "loop"), workerv1.FilesError_CODE_OUTSIDE_ROOT}, // a symlink loop
		{outside, workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "out"), workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "dir", "..", "..", "outside.txt"), workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{"/etc/passwd", workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{"", workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "dir"), workerv1.FilesError_CODE_NOT_A_FILE},
		{filepath.Join(root, "fifo"), workerv1.FilesError_CODE_NOT_A_FILE}, // and it does not hang
		{filepath.Join(root, "caf\xe9"), workerv1.FilesError_CODE_INVALID_NAME},
		{filepath.Join(root, "new\nline"), workerv1.FilesError_CODE_INVALID_NAME},
	} {
		_, c, ferr := ask(t, s, p, readMsg(fmt.Sprintf("req_%d", i), tc.path, true))
		if ferr.GetCode() != tc.want || c != nil {
			t.Errorf("read %q = %v, want %v", tc.path, ferr, tc.want)
		}
		if strings.Contains(ferr.GetDetail(), root) {
			t.Errorf("read %q: detail %q names a path", tc.path, ferr.GetDetail())
		}
	}
}

func TestReadPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	root, workspace := testTree(t)
	f := filepath.Join(root, "locked")
	write(t, f, []byte("x"))
	if err := os.Chmod(f, 0); err != nil {
		t.Fatal(err)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	if _, _, ferr := ask(t, s, p, readMsg("req_1", f, false)); ferr.GetCode() != workerv1.FilesError_CODE_PERMISSION_DENIED {
		t.Fatalf("read an unreadable file = %v, want CODE_PERMISSION_DENIED", ferr)
	}
}

func TestSensitiveNames(t *testing.T) {
	for _, name := range []string{
		".env", ".ENV", ".env.local", ".env.production", "server.pem", "tls.key", "Server.KEY", "a.p12", "b.pfx",
		"id_rsa", "id_rsa.pub", "id_ecdsa", "id_ed25519", "id_ed25519.pub", ".netrc", ".npmrc", ".pypirc",
		".git-credentials", "credentials", "Credentials.json", "hosts.yml",
	} {
		if !Sensitive(name) {
			t.Errorf("Sensitive(%q) = false", name)
		}
	}
	for _, name := range []string{
		"env", ".envrc", ".environment", "key", "key.txt", "pem", "my_id_rsa", "credentials.txt", "hosts.yaml", "README.md", "",
	} {
		if Sensitive(name) {
			t.Errorf("Sensitive(%q) = true", name)
		}
	}
}

// A FIFO or a symlink swapped in for a file after its path was resolved is
// refused, and never blocks: the open is O_NONBLOCK|O_NOFOLLOW, then fstat.
func TestReadRefusesWhatIsSwappedInAfterResolving(t *testing.T) {
	root, workspace := testTree(t)
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	write(t, outside, []byte("secret"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 2 * time.Second})
	for i, tc := range []struct {
		swap func(path string) error
		want workerv1.FilesError_Code
	}{
		{func(path string) error { return syscall.Mkfifo(path, 0o644) }, workerv1.FilesError_CODE_NOT_A_FILE},
		{func(path string) error { return os.Symlink(outside, path) }, workerv1.FilesError_CODE_OUTSIDE_ROOT},
	} {
		f := filepath.Join(root, fmt.Sprintf("f%d", i))
		write(t, f, []byte("x"))
		s.openHook = func(path string) {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := tc.swap(path); err != nil {
				t.Error(err)
			}
		}
		start := time.Now()
		_, c, ferr := ask(t, s, p, readMsg(fmt.Sprintf("req_%d", i), f, false))
		if ferr.GetCode() != tc.want || c != nil {
			t.Errorf("swap %d: %v, want %v", i, ferr, tc.want)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("swap %d: answered after %v", i, d)
		}
	}
}

// A symlink swapped in for a file after its path was resolved, before the
// first lstat, is refused as outside the root, as the open would refuse
// it.
func TestReadRefusesASymlinkSwappedInBeforeTheLstat(t *testing.T) {
	root, workspace := testTree(t)
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	write(t, outside, []byte("secret"))
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	s.resolvedHook = func(path string) {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Error(err)
		}
	}
	_, c, ferr := ask(t, s, p, readMsg("req_1", f, false))
	if ferr.GetCode() != workerv1.FilesError_CODE_OUTSIDE_ROOT || c != nil {
		t.Fatalf("%v, want CODE_OUTSIDE_ROOT", ferr)
	}
}
