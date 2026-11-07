package api_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
)

// The context slot's upload through the two proxies a browser may reach it
// by (spec 2026-11-03-context-slot-design.md §4.5, task C4): production's
// nginx site, infra/deploy/nginx/ro.conf, and the dashboard's own /api/v1
// rewrite (apps/web/next.config.ts) for installs without that file.
//
// A proxy must carry a file at the limit unchanged, and let a refusal sent
// before the body is read reach the client as the control plane's answer,
// which the browser switches on.

// proxyTarget is one way to the control plane.
type proxyTarget struct {
	base   string // the origin the browser is on
	client *http.Client
}

// post uploads size bytes of a fixed pseudo-random stream through the proxy
// and says what came back. The sum is of the bytes sent.
func (p proxyTarget) post(t *testing.T, token, workerID string, size int64) (status int, ctype string, body []byte, sum string, err error) {
	t.Helper()
	req, err := http.NewRequest("POST", p.base+contextPath(workerID, slotQuery()), stream(size))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Origin", p.base)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, "", nil, "", err
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), body, streamSum(t, size), nil
}

// send posts size bytes to path as the signed-in browser does.
func (p proxyTarget) send(t *testing.T, token, path string, size int64) (int, string, error) {
	t.Helper()
	req, err := http.NewRequest("POST", p.base+path, stream(size))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Origin", p.base)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), nil
}

// stream is size bytes of a fixed pseudo-random stream: every byte value, and
// nothing a proxy could compress or skip.
func stream(size int64) io.Reader { return io.LimitReader(mrand.NewChaCha8([32]byte{1}), size) }

// streamSum is the sha256 of stream(size), computed on its own: a refused
// body may still be being sent by the client's transport.
func streamSum(t *testing.T, size int64) string {
	t.Helper()
	h := sha256.New()
	if _, err := io.Copy(h, stream(size)); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// refusingWorker refuses every upload at its begin, before any chunk.
func refusingWorker(code workerv1.ContextError_Code) slotHandler {
	return func(w *slotWorker, req *workerv1.ContextRequest) {
		if req.GetBegin() != nil {
			w.fail(req, code, "the slot is full")
		}
	}
}

// checkUploadsThrough is what each proxy must do.
//
// mayReset is for a proxy that may drop the connection when the control plane
// answers without reading the body: then a refusal reaches the client either as
// the control plane's answer or as a reset, never as anything else.
func checkUploadsThrough(t *testing.T, e *env, token string, p proxyTarget, mayReset bool) {
	t.Run("a file at the limit arrives unchanged", func(t *testing.T) {
		w := e.startWorker(t, e.ownerID, goodWorker())
		status, _, body, sum, err := p.post(t, token, w.id, contextslot.MaxFileBytes)
		if err != nil {
			t.Fatalf("upload: %v", err)
		}
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		if status != http.StatusCreated || out["size"] != float64(contextslot.MaxFileBytes) || out["sha256"] != sum {
			t.Fatalf("a 50 MiB upload = %d %s; want 201 with the sent bytes' sha256 %s", status, body, sum)
		}
		if got := w.count("chunk"); got != contextslot.MaxFileBytes/(32<<10) {
			t.Fatalf("the worker got %d chunks", got)
		}
	})

	// The worker refuses at the begin, so the control plane answers having read
	// none of the body. The spec (§4.6) feared this might reach the browser as
	// a network error; through these proxies it arrives as the answer.
	t.Run("a refused file at the limit gets the control plane's answer", func(t *testing.T) {
		w := e.startWorker(t, e.ownerID, refusingWorker(workerv1.ContextError_CODE_SLOT_FULL))
		status, ctype, body, _, err := p.post(t, token, w.id, contextslot.MaxFileBytes)
		wantRefusal(t, status, ctype, body, err, mayReset, http.StatusConflict, "slot_full")
		if got := w.count("chunk"); got != 0 {
			t.Fatalf("a refused upload sent %d chunks", got)
		}
	})

	t.Run("one byte past the limit is the control plane's 413", func(t *testing.T) {
		w := e.startWorker(t, e.ownerID, goodWorker())
		status, ctype, body, _, err := p.post(t, token, w.id, contextslot.MaxFileBytes+1)
		wantRefusal(t, status, ctype, body, err, mayReset, http.StatusRequestEntityTooLarge, "too_large")
		if got := w.kinds(); len(got) != 0 {
			t.Fatalf("an upload over the limit reached the worker: %v", got)
		}
	})
}

// wantRefusal checks a refusal sent before the body was read: the control
// plane's problem, or, where the proxy may drop the connection instead, a
// connection reset. The browser sees the reset as a network error (spec §4.6).
func wantRefusal(t *testing.T, status int, ctype string, body []byte, err error, mayReset bool, wantStatus int, wantCode string) {
	t.Helper()
	if err != nil {
		if mayReset && errors.Is(err, syscall.ECONNRESET) {
			t.Logf("the proxy reset the connection instead of passing on %d %s", wantStatus, wantCode)
			return
		}
		t.Fatalf("a refused upload reached the client as an error, not an answer: %v", err)
	}
	wantProblemBody(t, status, ctype, body, wantStatus, wantCode)
}

// wantProblemBody checks for the control plane's problem with code, not a
// proxy's page.
func wantProblemBody(t *testing.T, status int, ctype string, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(body, &p); err != nil || status != wantStatus || ctype != "application/problem+json" || p["code"] != wantCode {
		t.Fatalf("got %d %q %.300s; want the control plane's %d %s", status, ctype, body, wantStatus, wantCode)
	}
}

func TestUploadThroughNginx(t *testing.T) {
	ports := freePorts(t, 2)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1:" + ports[0]
	// nginx passes $host, without the port, so the browser's Origin is allowed
	// by RO_WEB_ORIGINS here; in production the two are the same host name.
	e := newEnv(t, envOptions{contextSlot: true, origins: []string{host}, listener: ln})
	token := e.signIn(t)
	base, client, dir := startNginx(t, ln.Addr().String(), ports[0], ports[1])

	for _, proto := range []string{"HTTP/2", "HTTP/1.1"} {
		t.Run(proto, func(t *testing.T) {
			p := proxyTarget{base: base, client: client(proto == "HTTP/2")}
			checkUploadsThrough(t, e, token, p, false)

			// Past the location's own 51m, nginx answers before the control
			// plane hears of it. The browser checks the size first; this
			// is a client that did not.
			t.Run("past 51 MiB nginx refuses it", func(t *testing.T) {
				w := e.startWorker(t, e.ownerID, goodWorker())
				status, ctype, _, _, err := p.post(t, token, w.id, 51<<20+1)
				if err != nil {
					t.Fatalf("upload: %v", err)
				}
				if status != http.StatusRequestEntityTooLarge || strings.Contains(ctype, "problem+json") {
					t.Fatalf("got %d %q; want nginx's own 413", status, ctype)
				}
				if got := w.kinds(); len(got) != 0 {
					t.Fatalf("an upload nginx refused reached the worker: %v", got)
				}
			})

			// The location is this route only: every other one keeps 1 MiB,
			// including a path that merely starts like it.
			// The server-level headers reach this location too: one of its
			// own would drop them all (check.sh refuses that statically).
			t.Run("the server's headers are kept", func(t *testing.T) {
				w := e.startWorker(t, e.ownerID, goodWorker())
				req, err := http.NewRequest("POST", base+contextPath(w.id, slotQuery()), strings.NewReader("hi"))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Origin", base)
				req.AddCookie(&http.Cookie{Name: "ro_session", Value: token})
				resp, err := p.client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusCreated || resp.Header.Get("Strict-Transport-Security") == "" ||
					resp.Header.Get("Cache-Control") != "no-store" {
					t.Fatalf("got %d, HSTS %q, Cache-Control %q", resp.StatusCode,
						resp.Header.Get("Strict-Transport-Security"), resp.Header.Get("Cache-Control"))
				}
			})

			for _, path := range []string{
				"/api/v1/auth/login",
				"/api/v1/workers/wrk_x/context/",
				"/api/v1/workers/wrk_x/context/more",
				"/api/v1/workers/wrk_x/files",
			} {
				t.Run("2 MiB to "+path+" is refused by nginx", func(t *testing.T) {
					status, ctype, err := p.send(t, token, path, 2<<20)
					if err != nil {
						t.Fatalf("post: %v", err)
					}
					if status != http.StatusRequestEntityTooLarge || strings.Contains(ctype, "problem+json") {
						t.Fatalf("got %d %q; want nginx's own 413", status, ctype)
					}
				})
			}
		})
	}

	// No log keeps a folder or a file name (D-069): the route's query is
	// left out of its access log, which still records the request.
	t.Run("the access log has no name", func(t *testing.T) {
		logged, err := os.ReadFile(filepath.Join(dir, "access.log"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(logged), "/context") {
			t.Fatalf("the uploads were not logged at all:\n%s", logged)
		}
		for _, secret := range []string{"DIRMARKER", "NAMEMARKER", "directory=", "name="} {
			if strings.Contains(string(logged), secret) {
				t.Fatalf("the access log holds %q:\n%.2000s", secret, logged)
			}
		}
	})
}

// TestUploadThroughTheWebProxy is the same upload through the dashboard's
// /api/v1 rewrite, which installs without production's nginx site use. Like
// TestStreamThroughTheWebProxy it needs the web app running with its rewrite
// pointed at the address this test listens on, so it is skipped unless both
// are set. The rewrite is fixed at build time, so for `next start`:
//
//	RO_CONTROL_PLANE_URL=http://127.0.0.1:18080 pnpm --filter @ro/web build
//	RO_WEB_PORT=13000 pnpm --filter @ro/web start
//	RO_TEST_WEB_URL=http://localhost:13000 RO_TEST_WEB_UPSTREAM=127.0.0.1:18080 \
//	  go test -run TestUploadThroughTheWebProxy ./internal/controlplane/api/
//
// `next dev` with the same RO_CONTROL_PLANE_URL works as well.
func TestUploadThroughTheWebProxy(t *testing.T) {
	webURL, upstream := os.Getenv("RO_TEST_WEB_URL"), os.Getenv("RO_TEST_WEB_UPSTREAM")
	if webURL == "" || upstream == "" {
		t.Skip("set RO_TEST_WEB_URL and RO_TEST_WEB_UPSTREAM to run against a live web app")
	}
	origin := strings.TrimSuffix(webURL, "/")
	webHost := strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")
	ln, err := net.Listen("tcp", upstream)
	if err != nil {
		t.Fatalf("listen on %s: %v", upstream, err)
	}
	e := newEnv(t, envOptions{contextSlot: true, origins: []string{webHost}, listener: ln})
	token := e.signIn(t)
	checkUploadsThrough(t, e, token, proxyTarget{base: origin, client: &http.Client{Timeout: 2 * time.Minute}}, true)
}

// freePorts returns n loopback ports that were free a moment ago.
func freePorts(t *testing.T, n int) []string {
	t.Helper()
	var ports []string
	for range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		ports = append(ports, port)
		_ = ln.Close()
	}
	return ports
}

// startNginx runs production's nginx site in a throwaway configuration, as
// infra/deploy/check.sh tests it: a self-signed certificate, loopback ports,
// and the control plane's upstream pointed at upstream. The live nginx is not
// touched. It skips without nginx. client gives an HTTPS client that trusts
// the certificate, speaking HTTP/2 as a browser does, or HTTP/1.1.
func startNginx(t *testing.T, upstream, tlsPort, plainPort string) (string, func(h2 bool) *http.Client, string) {
	t.Helper()
	bin, err := exec.LookPath("nginx")
	if err != nil {
		if _, statErr := os.Stat("/usr/sbin/nginx"); statErr != nil {
			t.Skip("nginx is not installed")
		}
		bin = "/usr/sbin/nginx"
	}
	dir := t.TempDir()
	certPEM := writeSelfSigned(t, dir)

	site, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "infra", "deploy", "nginx", "ro.conf"))
	if err != nil {
		t.Fatal(err)
	}
	conf := string(site)
	for _, r := range [][2]string{
		{"/etc/letsencrypt/live/ro.example.com/fullchain.pem", filepath.Join(dir, "cert.pem")},
		{"/etc/letsencrypt/live/ro.example.com/privkey.pem", filepath.Join(dir, "key.pem")},
		{"listen 80;", "listen 127.0.0.1:" + plainPort + ";"},
		{"listen [::]:80;", ""},
		{"listen 443 ssl http2;", "listen 127.0.0.1:" + tlsPort + " ssl http2;"},
		{"listen [::]:443 ssl http2;", ""},
		{"server 127.0.0.1:8180;", "server " + upstream + ";"},
		{"access_log /var/log/nginx/access.log ro_no_query;", "access_log " + filepath.Join(dir, "access.log") + " ro_no_query;"},
	} {
		if !strings.Contains(conf, r[0]) {
			t.Fatalf("ro.conf no longer has %q; update this test with it", r[0])
		}
		conf = strings.ReplaceAll(conf, r[0], r[1])
	}
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "site.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	main := fmt.Sprintf(`daemon off;
master_process off;
pid %[1]s/nginx.pid;
error_log %[1]s/error.log;
events {}
http {
  access_log %[1]s/default-access.log;
  client_body_temp_path %[2]s; proxy_temp_path %[2]s; fastcgi_temp_path %[2]s;
  uwsgi_temp_path %[2]s; scgi_temp_path %[2]s;
  include %[1]s/site.conf;
}
`, dir, tmp)
	if err := os.WriteFile(filepath.Join(dir, "nginx.conf"), []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-p", dir, "-e", filepath.Join(dir, "error.log"), "-c", filepath.Join(dir, "nginx.conf"))
	// A test binary that dies (a timeout, a panic) takes nginx with it.
	cmd.SysProcAttr = nginxProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			if log, err := os.ReadFile(filepath.Join(dir, "error.log")); err == nil {
				t.Logf("nginx error.log:\n%s", log)
			}
		}
	})
	addr := "127.0.0.1:" + tlsPort
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = c.Close()
			break
		}
		select {
		case <-exited:
			log, _ := os.ReadFile(filepath.Join(dir, "error.log"))
			t.Fatalf("nginx exited:\n%s", log)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("nginx did not listen on %s: %v", addr, err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	client := func(h2 bool) *http.Client {
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, ForceAttemptHTTP2: h2}
		if !h2 {
			tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		}
		t.Cleanup(tr.CloseIdleConnections)
		return &http.Client{Transport: tr, Timeout: 2 * time.Minute}
	}
	return "https://" + addr, client, dir
}

// writeSelfSigned writes cert.pem and key.pem for 127.0.0.1 into dir and
// returns the certificate.
func writeSelfSigned(t *testing.T, dir string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPEM
}
