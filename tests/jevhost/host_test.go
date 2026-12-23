//go:build debug && linux && amd64 && cgo

// Package jevhost exercises the native plugin through CPA's public HTTP API.
// From the repo root, cache dependencies once with Go 1.27.3:
//
//	go mod download
//	(cd "$(go list -m -f '{{.Dir}}' github.com/router-for-me/CLIProxyAPI/v8)" && go list -tags debug -deps ./cmd/server >/dev/null)
//
// Run offline (omit KEY_MODEL_ACCESS_SO to test without caller policies):
//
//	JEVHOST=1 KEY_MODEL_ACCESS_SO=/path/to/key-model-access.so go test -tags debug -count=1 -v ./tests/jevhost
package jevhost

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const model = "opencode-go/jev-1.16"
const decision = `{"model":"` + model + `","input":{"ticket":7},"questions":[{"type":"predicate","name":"urgent","instructions":"Urgent?"}]}`

func goCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", cmd, err, out)
	}
	return strings.TrimSpace(string(out))
}

func startHost(t *testing.T, upstream, policy string) string {
	t.Helper()
	dir := t.TempDir()
	plugins := filepath.Join(dir, "plugins/linux/amd64")
	if err := os.MkdirAll(plugins, 0700); err != nil {
		t.Fatal(err)
	}
	const module = "github.com/router-for-me/CLIProxyAPI/v8"
	version, src, ok := strings.Cut(goCmd(t, "../..", "list", "-m", "-f", "{{if not .Replace}}{{.Version}} {{.Dir}}{{end}}", module), " ")
	if !ok || version != "v8.1.17" || src == "" {
		t.Fatalf("need cached CPA v8.1.17, got %q %q", version, src)
	}
	bin := filepath.Join(dir, "cpa")
	goCmd(t, src, "build", "-tags", "debug", "-mod=readonly", "-ldflags", "-X main.Version="+version, "-o", bin, "./cmd/server")
	goCmd(t, "../..", "build", "-tags", "debug", "-mod=readonly", "-buildmode=c-shared", "-o", filepath.Join(plugins, "opencode-go-cliproxyapi.so"), ".")

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().(*net.TCPAddr)
	listener.Close()
	cfg := fmt.Sprintf(`config-version: 8
server:
  host: 127.0.0.1
  port: %d
management:
  disable-control-panel: true
  disable-auto-update-panel: true
access:
  api-keys: [allowed, denied]
plugins:
  enabled: true
  dir: plugins
  configs:
    opencode-go-cliproxyapi:
      enabled: true
      base-url: %s/v1
      allow-http: true
      api-keys: [{value: mock-upstream}]
      protocols: {systemone: true}
`, addr.Port, upstream)
	if policy != "" {
		data, err := os.ReadFile(policy)
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != "8cd522c24f9647b90eae50809a8aeec7b68cd55fd1c020f14ff9e087de904db5" {
			t.Fatal("expected key-model-access v0.2.2 linux amd64 shared library")
		}
		if err := os.WriteFile(filepath.Join(plugins, "key-model-access.so"), data, 0600); err != nil {
			t.Fatal(err)
		}
		scope := func(key string) [32]byte { return sha256.Sum256([]byte("cli-proxy-api:caller-scope:v1\x00" + key)) }
		cfg += fmt.Sprintf(`    key-model-access:
      enabled: true
      version: 2
      policies:
        - caller_scope: "%x"
          allow_models: [%s]
        - caller_scope: "%x"
          allow_models: [opencode-go/other]
`, scope("allowed"), model, scope("denied"))
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-config", "config.yaml", "-local-model")
	cmd.Dir = dir
	// No inherited credentials, real auth files or remote version checks:
	// Go bypasses these dead proxies for the loopback mock only.
	cmd.Env = []string{"HOME=" + dir, "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1"}
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Log(log.String())
		} else {
			for line := range strings.SplitSeq(log.String(), "\n") {
				if strings.Contains(line, "plugin loaded") || strings.Contains(line, "plugin registered") || strings.HasPrefix(line, "CLIProxyAPI Version:") {
					t.Log(line)
				}
			}
		}
	})
	return "http://" + addr.String() + "/v1"
}

func TestDecisions(t *testing.T) {
	if os.Getenv("JEVHOST") != "1" {
		t.Skip("set JEVHOST=1 to build and run CPA v8.1.17")
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"jev-1.16","type":"decision","recommended_api":"systemone"}]}`)
			return
		}
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer mock-upstream" {
			t.Errorf("unexpected upstream request %s %s or wrong bearer", r.Method, r.URL)
		}
		body, _ := io.ReadAll(r.Body)
		checkJSON(t, body, `{"model":"jev-1.16","state":{"ticket":7},"questions":{"urgent":{"type":"noul","instructions":"Urgent?","criteria":{"true":"","false":""}}}}`)
		io.WriteString(w, `{"answers":{"urgent":{"type":"noul","noul":0.87}}}`)
	}))
	t.Cleanup(upstream.Close)
	policy := os.Getenv("KEY_MODEL_ACCESS_SO")
	base := startHost(t, upstream.URL, policy)
	client := &http.Client{Timeout: 5 * time.Second}
	do := func(key, path, body string) (int, []byte) {
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return 0, []byte(err.Error())
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s /v1%s: %d %s", key, method, path, resp.StatusCode, data)
		return resp.StatusCode, data
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		status, body := do("allowed", "/models", "")
		if status == 200 && bytes.Contains(body, []byte(model)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("model not published: %d %s", status, body)
		}
	}
	for _, key := range []string{"allowed", "denied"} {
		status, body := do(key, "/models?client_version=pi", "")
		var catalog struct {
			Models []struct {
				Slug      string `json:"slug"`
				Decisions bool   `json:"supports_decisions"`
			} `json:"models"`
		}
		if status != 200 || json.Unmarshal(body, &catalog) != nil {
			t.Fatalf("pi catalog: HTTP %d", status)
		}
		found := false
		for _, entry := range catalog.Models {
			if entry.Slug == model {
				found = true
				if !entry.Decisions {
					t.Error("missing supports_decisions")
				}
			}
		}
		if found != (key == "allowed" || policy == "") {
			t.Errorf("unexpected Pi catalog for %s", key)
		}
	}
	status, body := do("allowed", "/decisions", decision)
	if status != 200 || calls.Load() != 1 {
		t.Fatalf("decisions: %d %s, upstream calls=%d", status, body, calls.Load())
	}
	checkJSON(t, body, `{"model":"`+model+`","answers":[{"type":"predicate","name":"urgent","probability":0.87}]}`)
	reject := func(key, path, payload string, want int) {
		t.Helper()
		status, body := do(key, path, payload)
		if status != want || calls.Load() != 1 {
			t.Errorf("%s %s: %d %s (want %d), upstream calls=%d", key, path, status, body, want, calls.Load())
		}
	}
	reject("allowed", "/decisions", `{"stream":true,`+decision[1:], 400)
	reject("allowed", "/chat/completions", `{"model":"`+model+`","messages":[{"role":"user","content":"Hi"}]}`, 400)
	if policy != "" {
		status, body := do("denied", "/models", "")
		if status != 200 || bytes.Contains(body, []byte(model)) {
			t.Errorf("denied catalog: %d %s", status, body)
		}
		reject("denied", "/decisions", decision, 403)
	} else {
		t.Log("KEY_MODEL_ACCESS_SO unset: scoped caller checks omitted")
	}
}

func checkJSON(t *testing.T, data []byte, expected string) {
	t.Helper()
	var got, want any
	if json.Unmarshal(data, &got) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %s, want %s", data, expected)
	}
}
