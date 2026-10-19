package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	cases := map[string]string{
		"status":           "status",
		"worker status":    "worker status",
		"objective create": "objective",
	}
	for in, want := range cases {
		c, _, ok := lookup(strings.Fields(in))
		if !ok || c.name != want {
			t.Errorf("lookup(%q) = %q, %v", in, c.name, ok)
		}
	}
	if _, _, ok := lookup([]string{"worker"}); ok {
		t.Error(`lookup("worker") matched`)
	}
}

func TestStatus(t *testing.T) {
	isolate(t, "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"control_plane":{"status":"ok","version":"1.2.3"},"database":{"status":"ok"},
			"context_engine":{"status":"unavailable"},"workers":{"total":2,"online":1}}`))
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "status"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, want := range []string{"1 online / 2 registered", "context engine  unavailable", "1.2.3"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestPlannedAndUnknownCommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"approve"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "not implemented") {
		t.Errorf("planned: exit %d, %s", code, errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"frobnicate"}, &out, &errOut); code != 2 {
		t.Errorf("unknown: exit %d", code)
	}
}

func TestControlPlaneDown(t *testing.T) {
	isolate(t, "", "")
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", "http://127.0.0.1:1", "status"}, &out, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), "unreachable") {
		t.Errorf("exit %d: %s", code, errOut.String())
	}
}

func TestWorkerShowsTagsAndTheNotesFirstLine(t *testing.T) {
	isolate(t, "", "")
	const id = "worker_01hzz0000000000000000000ab"
	t.Setenv("RO_WORKER_ID", id)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/workers/"+id {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + id + `","display_name":"build-box","host_name":"ubuntu","status":"online",
			"os":"linux","architecture":"arm64","worker_version":"0.3.0","session":null,
			"tags":["acme-api","gpu"],"notes":"Runs the\tAcme agent.\nRepo in ~/src/acme."}`))
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "worker", "status"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, want := range []string{`(?m)^tags +acme-api, gpu$`, `(?m)^notes +Runs the Acme agent\. …$`} {
		if !regexp.MustCompile(want).MatchString(out.String()) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Repo in") {
		t.Errorf("output has more than the notes' first line:\n%s", out.String())
	}
}
