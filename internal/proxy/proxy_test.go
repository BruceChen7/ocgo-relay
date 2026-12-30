package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type capturedRequest struct {
	Method        string
	Path          string
	RawQuery      string
	Authorization string
	APIKeyHeader  string
	Session       string
	OCGoSession   string
	UserAgent     string
	Body          string
}

type captureLog struct {
	mu    sync.Mutex
	items []capturedRequest
}

func (c *captureLog) add(r capturedRequest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = append(c.items, r)
}

func (c *captureLog) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *captureLog) last(t *testing.T) capturedRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) == 0 {
		t.Fatal("no captured request")
	}
	return c.items[len(c.items)-1]
}

func newTestGateway(t *testing.T, handler http.HandlerFunc) (*Server, *captureLog, *httptest.Server) {
	t.Helper()
	captured := &captureLog{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured.add(capturedRequest{
			Method:        r.Method,
			Path:          r.URL.Path,
			RawQuery:      r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"),
			APIKeyHeader:  r.Header.Get("x-api-key"),
			Session:       r.Header.Get("x-opencode-session"),
			OCGoSession:   r.Header.Get("x-ocgo-session"),
			UserAgent:     r.Header.Get("User-Agent"),
			Body:          string(body),
		})
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)

	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gateway.SetAPIKey("oc_sk_test")
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})
	return gateway, captured, upstream
}

func post(t *testing.T, gateway *Server, path, body string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	return resp
}

func TestRoutesAndRewritesAuth(t *testing.T) {
	gateway, captured, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	})

	cases := []struct {
		path      string
		upstream  string
		method    string
		needsBody bool
	}{
		{"/v1/chat/completions", "/inference/go/openai/v1/chat/completions", http.MethodPost, true},
		{"/chat/completions", "/inference/go/openai/v1/chat/completions", http.MethodPost, true},
		{"/v1/responses", "/inference/go/openai/v1/responses", http.MethodPost, true},
		{"/responses", "/inference/go/openai/v1/responses", http.MethodPost, true},
		{"/models/gemini-4-argon:streamGenerateContent", "/inference/go/google/v1beta/models/gemini-4-argon:streamGenerateContent", http.MethodPost, true},
		{"/v1/models", "/inference/go/v1/models", http.MethodGet, false},
		{"/anthropic/v1/messages", "/inference/go/anthropic/v1/messages", http.MethodPost, true},
		{"/v1/messages", "/inference/go/anthropic/v1/messages", http.MethodPost, true},
	}
	for _, tc := range cases {
		before := captured.len()
		var resp *http.Response
		if tc.method == http.MethodGet {
			request, _ := http.NewRequest(http.MethodGet, "http://"+gateway.Addr()+tc.path, nil)
			var err error
			resp, err = http.DefaultClient.Do(request)
			if err != nil {
				t.Fatalf("%s: %v", tc.path, err)
			}
		} else {
			resp = post(t, gateway, tc.path, `{"model":"glm-5.3","messages":[{"role":"user","content":"hello"}]}`, map[string]string{
				"Authorization": "Bearer local-client-key",
				"x-api-key":     "local-x-api-key",
			})
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", tc.path, resp.StatusCode)
		}
		if captured.len() != before+1 {
			t.Fatalf("%s: captured %d requests", tc.path, captured.len()-before)
		}
		got := captured.last(t)
		if got.Path != tc.upstream {
			t.Errorf("%s: upstream path = %q, want %q", tc.path, got.Path, tc.upstream)
		}
		if got.Authorization != "Bearer oc_sk_test" {
			t.Errorf("%s: Authorization = %q", tc.path, got.Authorization)
		}
		if got.APIKeyHeader != "" {
			t.Errorf("%s: x-api-key leaked upstream: %q", tc.path, got.APIKeyHeader)
		}
		if got.UserAgent != DefaultUserAgent {
			t.Errorf("%s: User-Agent = %q, want %q", tc.path, got.UserAgent, DefaultUserAgent)
		}
	}
}

func TestQueryAndSessionHeaders(t *testing.T) {
	gateway, captured, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	body := `{"model":"glm-5.3","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"first question"}]}`

	resp := post(t, gateway, "/v1/chat/completions?trace=1", body, map[string]string{"User-Agent": "TestClient/1.0", "x-opencode-session": "ses_explicit"})
	_ = resp.Body.Close()
	got := captured.last(t)
	if got.RawQuery != "trace=1" {
		t.Errorf("RawQuery = %q", got.RawQuery)
	}
	if got.Session != "ses_explicit" {
		t.Errorf("explicit session = %q", got.Session)
	}
	if got.UserAgent != DefaultUserAgent {
		t.Errorf("User-Agent = %q, want %q", got.UserAgent, DefaultUserAgent)
	}

	resp = post(t, gateway, "/v1/chat/completions", body, nil)
	_ = resp.Body.Close()
	first := captured.last(t).Session
	if !strings.HasPrefix(first, "ses_") || len(first) != len("ses_")+10 {
		t.Fatalf("synthesized session = %q", first)
	}

	resp = post(t, gateway, "/v1/chat/completions", body, nil)
	_ = resp.Body.Close()
	second := captured.last(t).Session
	if second != first {
		t.Errorf("same conversation changed session: %q -> %q", first, second)
	}

	other := `{"model":"glm-5.3","messages":[{"role":"user","content":"another question"}]}`
	resp = post(t, gateway, "/v1/chat/completions", other, nil)
	_ = resp.Body.Close()
	third := captured.last(t).Session
	if third == first {
		t.Errorf("different conversation reused session %q", first)
	}
}

func TestSubagentRequestsShareRootStickyKey(t *testing.T) {
	gateway, captured, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	gateway.SetAccounts([]Account{
		{ID: "acct_a", APIKey: "oc_sk_key_a"},
		{ID: "acct_b", APIKey: "oc_sk_key_b"},
	})
	body := `{"model":"glm-5.3","messages":[{"role":"user","content":"same conversation"}]}`

	resp := post(t, gateway, "/v1/chat/completions", body, map[string]string{
		"x-opencode-session": "root-session",
	})
	_ = resp.Body.Close()
	main := captured.last(t)

	resp = post(t, gateway, "/v1/chat/completions", body, map[string]string{
		"x-ocgo-session":     "root-session",
		"x-opencode-session": "child-session-a",
	})
	_ = resp.Body.Close()
	childA := captured.last(t)
	if childA.Authorization != main.Authorization {
		t.Fatalf("subagent used %q, main session used %q", childA.Authorization, main.Authorization)
	}
	if childA.Session != "child-session-a" {
		t.Fatalf("upstream session = %q, want child-session-a", childA.Session)
	}
	if childA.OCGoSession != "" {
		t.Fatalf("x-ocgo-session leaked upstream: %q", childA.OCGoSession)
	}

	resp = post(t, gateway, "/v1/chat/completions", body, map[string]string{
		"x-ocgo-session":     "root-session",
		"x-opencode-session": "child-session-b",
	})
	_ = resp.Body.Close()
	childB := captured.last(t)
	if childB.Authorization != main.Authorization {
		t.Fatalf("second subagent used %q, main session used %q", childB.Authorization, main.Authorization)
	}
	if childB.Session != "child-session-b" {
		t.Fatalf("upstream session = %q, want child-session-b", childB.Session)
	}
}

func TestNativeSessionHeaderIsUsedAsStickyKey(t *testing.T) {
	gateway, captured, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	gateway.SetAccounts([]Account{
		{ID: "acct_a", APIKey: "oc_sk_key_a"},
		{ID: "acct_b", APIKey: "oc_sk_key_b"},
	})

	resp := post(t, gateway, "/v1/chat/completions", `{"messages":[{"role":"user","content":"first turn"}]}`, map[string]string{"session-id": "pi-root-session"})
	_ = resp.Body.Close()
	first := captured.last(t)
	resp = post(t, gateway, "/v1/chat/completions", `{"messages":[{"role":"user","content":"second turn"}]}`, map[string]string{"session-id": "pi-root-session"})
	_ = resp.Body.Close()
	second := captured.last(t)

	if first.Authorization != second.Authorization {
		t.Fatalf("native session header did not stick: %q vs %q", first.Authorization, second.Authorization)
	}
	if first.Session == "" || second.Session == "" {
		t.Fatalf("synthesized upstream sessions were empty: %q %q", first.Session, second.Session)
	}
	if first.Session != second.Session {
		t.Fatalf("native session header should synthesize one stable upstream session: %q vs %q", first.Session, second.Session)
	}
}

func TestMissingKeyAndHealth(t *testing.T) {
	gateway, _, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	gateway.SetAPIKey("")
	resp := post(t, gateway, "/v1/chat/completions", `{}`, nil)
	var payload map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("missing key status = %d", resp.StatusCode)
	}

	health, err := http.Get("http://" + gateway.Addr() + "/healthz")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	_ = health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Errorf("health status = %d", health.StatusCode)
	}

	notFound := post(t, gateway, "/unknown", `{}`, nil)
	_ = notFound.Body.Close()
	if notFound.StatusCode != http.StatusNotFound {
		t.Errorf("unknown path status = %d", notFound.StatusCode)
	}
}

func TestStreamingIsFlushed(t *testing.T) {
	upstreamDone := make(chan struct{})
	gateway, _, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: first\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-upstreamDone:
		case <-time.After(2 * time.Second):
		}
		_, _ = io.WriteString(w, "data: second\n\n")
	})
	resp := post(t, gateway, "/v1/chat/completions", `{"model":"glm-5.3","messages":[{"role":"user","content":"stream"}]}`, map[string]string{"Accept": "text/event-stream"})
	defer resp.Body.Close()
	first := make([]byte, len("data: first\n\n"))
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatalf("read first chunk: %v", err)
	}
	if string(first) != "data: first\n\n" {
		t.Fatalf("first chunk = %q", first)
	}
	close(upstreamDone)
	rest, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(rest), "data: second") {
		t.Fatalf("second chunk missing: %q", rest)
	}
}

func TestNormalizeAPIKey(t *testing.T) {
	cases := []struct{ in, want string }{
		{"oc_sk_abc123", "oc_sk_abc123"},
		{"  oc_sk_abc123\n", "oc_sk_abc123"},
		{`"oc_sk_abc123"`, "oc_sk_abc123"},
		{`'oc_sk_abc123'`, "oc_sk_abc123"},
		{"`oc_sk_abc123`", "oc_sk_abc123"},
		{"OPENCODE_API_KEY=oc_sk_abc123", "oc_sk_abc123"},
		{"Authorization: Bearer oc_sk_abc123", "oc_sk_abc123"},
		{"<oc_sk_abc123>", "oc_sk_abc123"},
		{"oc_sk_ab\u200bc123", "oc_sk_abc123"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeAPIKey(tc.in); got != tc.want {
			t.Errorf("NormalizeAPIKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateKey(t *testing.T) {
	usageStatus := http.StatusOK
	modelsStatus := http.StatusOK
	modelsBody := `{"data":[{"id":"a"},{"id":"b"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/inference/go/v1/usage":
			w.WriteHeader(usageStatus)
		case "/inference/go/v1/models":
			w.WriteHeader(modelsStatus)
			if modelsStatus == http.StatusOK {
				_, _ = io.WriteString(w, modelsBody)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	base := server.URL + "/inference/go"
	ctx := context.Background()

	info, err := ValidateKey(ctx, base, "  good  ", server.Client())
	if err != nil || info.Models != 2 {
		t.Fatalf("valid key: info=%+v err=%v", info, err)
	}

	modelsStatus = http.StatusInternalServerError
	info, err = ValidateKey(ctx, base, "good", server.Client())
	if err != nil || info.Models != 0 {
		t.Fatalf("valid key without models: info=%+v err=%v", info, err)
	}
	modelsStatus = http.StatusOK

	usageStatus = http.StatusUnauthorized
	modelsStatus = http.StatusUnauthorized
	if _, err := ValidateKey(ctx, base, "good", server.Client()); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("401 both error = %v", err)
	}

	modelsStatus = http.StatusOK
	info, err = ValidateKey(ctx, base, "good", server.Client())
	if err != nil || info.Models != 2 {
		t.Fatalf("401 usage with models fallback: info=%+v err=%v", info, err)
	}

	usageStatus = http.StatusForbidden
	if _, err := ValidateKey(ctx, base, "good", server.Client()); !errors.Is(err, ErrNotEntitled) {
		t.Errorf("403 error = %v", err)
	}

	usageStatus = http.StatusInternalServerError
	modelsStatus = http.StatusOK
	info, err = ValidateKey(ctx, base, "good", server.Client())
	if err != nil || info.Models != 2 {
		t.Fatalf("500 usage with models fallback: info=%+v err=%v", info, err)
	}

	modelsStatus = http.StatusInternalServerError
	if _, err := ValidateKey(ctx, base, "good", server.Client()); err == nil || errors.Is(err, ErrInvalidKey) || errors.Is(err, ErrNotEntitled) {
		t.Errorf("500 both error = %v", err)
	}

	if _, err := ValidateKey(ctx, base, "bad", server.Client()); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("bad key error = %v", err)
	}
}

func TestUpstreamFailureReturnsBadGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	target := upstream.URL
	upstream.Close()
	gateway, err := New(Config{ListenAddr: "127.0.0.1:0", UpstreamBaseURL: target + "/inference/go"})
	if err != nil {
		t.Fatal(err)
	}
	gateway.SetAPIKey("oc_sk_test")
	if err := gateway.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	t.Cleanup(func() { _ = gateway.Stop(ctx) })
	resp := post(t, gateway, "/v1/chat/completions", `{"model":"glm-5.3"}`, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
}

func TestUpstreamConnectionPoolReusesConnections(t *testing.T) {
	var opened atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	upstream.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	upstream.Start()
	defer upstream.Close()

	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gateway.SetAPIKey("oc_sk_test")
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})

	client := &http.Client{Transport: &http.Transport{MaxIdleConns: 32, MaxIdleConnsPerHost: 32}}
	defer client.CloseIdleConnections()
	const workers = 8
	for wave := 0; wave < 3; wave++ {
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req, err := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+"/chat/completions", strings.NewReader(`{"model":"glm-5.3"}`))
				if err != nil {
					errCh <- err
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("x-opencode-session", "pool-session")
				resp, err := client.Do(req)
				if err != nil {
					errCh <- err
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}()
		}
		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("request failed: %v", err)
		}
	}
	if got := opened.Load(); got > workers {
		t.Fatalf("opened %d upstream connections across 3 waves of %d concurrent requests, want at most %d", got, workers, workers)
	}
}

func TestStopReleasesPort(t *testing.T) {
	gateway, err := New(Config{ListenAddr: "127.0.0.1:0", UpstreamBaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	gateway.SetAPIKey("oc_sk_test")
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := gateway.Addr()
	if !gateway.Running() {
		t.Fatal("gateway should be running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := gateway.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if gateway.Running() {
		t.Fatal("gateway should be stopped")
	}
	second, _ := New(Config{ListenAddr: addr, UpstreamBaseURL: "http://127.0.0.1:1"})
	if err := second.Start(); err != nil {
		t.Fatalf("port not released: %v", err)
	}
	_ = second.Stop(ctx)
}

func TestStopFlushesBindings(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	store := &memoryBindings{}
	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
		Bindings:        store,
	})
	if err != nil {
		t.Fatal(err)
	}
	gateway.SetAccounts([]Account{{ID: "acct_a", APIKey: "oc_sk_key_a"}})
	if err := gateway.Start(); err != nil {
		t.Fatal(err)
	}
	resp := post(t, gateway, "/v1/chat/completions", `{"model":"glm-5.3"}`, map[string]string{"x-opencode-session": "stop-session"})
	_ = resp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := gateway.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	persisted, saves := store.counts()
	if saves != 1 || persisted != 1 {
		t.Fatalf("Stop should flush bindings: bindings=%d saves=%d", persisted, saves)
	}
}

func TestSessionProbePreservesBody(t *testing.T) {
	type seenRequest struct {
		body          string
		sessionHeader string
		auth          string
	}
	var mu sync.Mutex
	var seen seenRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = seenRequest{body: string(body), sessionHeader: r.Header.Get("x-opencode-session"), auth: r.Header.Get("Authorization")}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
	})
	if err != nil {
		t.Fatal(err)
	}
	gateway.SetAccounts([]Account{{ID: "acct_a", APIKey: "oc_sk_key_a"}})
	if err := gateway.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})

	largeContent := strings.Repeat("x", maxSessionProbeBytes+1024)
	largeBody := `{"model":"glm-5.3","messages":[{"role":"system","content":"` + largeContent + `"},{"role":"user","content":"hello"}]}`
	cases := []struct {
		name          string
		body          string
		contentType   string
		unknownLength bool
	}{
		{"small json", `{"model":"glm-5.3","messages":[{"role":"user","content":"hello"}]}`, "application/json", false},
		{"malformed json", `{"messages":[`, "application/json", false},
		{"non-json content", "binary\x00payload", "application/octet-stream", false},
		{"large json known length", largeBody, "application/json", false},
		{"large json unknown length", largeBody, "application/json", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+"/v1/chat/completions", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", tc.contentType)
			if tc.unknownLength {
				req.ContentLength = -1
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			mu.Lock()
			got := seen
			mu.Unlock()
			if got.body != tc.body {
				t.Fatalf("upstream body mismatch: got %d bytes, want %d", len(got.body), len(tc.body))
			}
			if !strings.HasPrefix(got.sessionHeader, "ses_") || len(got.sessionHeader) != len("ses_")+10 {
				t.Fatalf("upstream session header = %q", got.sessionHeader)
			}
			if got.auth != "Bearer oc_sk_key_a" {
				t.Fatalf("upstream auth = %q", got.auth)
			}
		})
	}
}
