package proxy

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

func TestPromptCacheUsageHitPercent(t *testing.T) {
	cases := []struct {
		usage PromptCacheUsage
		want  int
	}{
		{PromptCacheUsage{InputTokens: 0}, 0},
		{PromptCacheUsage{InputTokens: -10}, 0},
		{PromptCacheUsage{CachedTokens: 6800, InputTokens: 9400}, 72},
		{PromptCacheUsage{CachedTokens: 6000, InputTokens: 9000}, 67},
		{PromptCacheUsage{CachedTokens: 12000, InputTokens: 10000}, 100},
		{PromptCacheUsage{CachedTokens: -5, InputTokens: 100}, 0},
	}
	for _, tc := range cases {
		if got := tc.usage.HitPercent(); got != tc.want {
			t.Errorf("HitPercent(%+v) = %d, want %d", tc.usage, got, tc.want)
		}
	}
	if err := quick.Check(func(cached, input int16) bool {
		percent := PromptCacheUsage{CachedTokens: int(cached), InputTokens: int(input)}.HitPercent()
		return percent >= 0 && percent <= 100
	}, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestCacheUsageAccumulatorFormats(t *testing.T) {
	cases := []struct {
		name          string
		payload       string
		wantOK        bool
		cached        int
		total         int
		write         int
		writeReported bool
		hit           int
	}{
		{
			name:    "openai chat",
			payload: `{"usage":{"prompt_tokens":9400,"completion_tokens":12,"prompt_tokens_details":{"cached_tokens":6800}}}`,
			wantOK:  true,
			cached:  6800,
			total:   9400,
			hit:     72,
		},
		{
			name:    "openai responses",
			payload: `{"usage":{"input_tokens":9400,"input_tokens_details":{"cached_tokens":6800},"output_tokens":12}}`,
			wantOK:  true,
			cached:  6800,
			total:   9400,
			hit:     72,
		},
		{
			name:          "anthropic",
			payload:       `{"usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":6000}}`,
			wantOK:        true,
			cached:        6000,
			total:         9000,
			write:         2000,
			writeReported: true,
			hit:           67,
		},
		{
			name:          "anthropic message_start",
			payload:       `{"type":"message_start","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":300}}}`,
			wantOK:        true,
			cached:        300,
			total:         420,
			write:         20,
			writeReported: true,
			hit:           71,
		},
		{
			name:    "responses completed envelope",
			payload: `{"type":"response.completed","response":{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":40}}}}`,
			wantOK:  true,
			cached:  40,
			total:   100,
			hit:     40,
		},
		{
			name:    "no usage",
			payload: `{"ok":true}`,
			wantOK:  false,
		},
		{
			name:    "zero input",
			payload: `{"usage":{"input_tokens":0,"cache_read_input_tokens":0}}`,
			wantOK:  false,
		},
		{
			name:    "invalid json",
			payload: `{not json`,
			wantOK:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var acc cacheUsageAccumulator
			acc.absorbJSON([]byte(tc.payload))
			usage, ok := acc.promptCacheUsage("acct_a", time.Unix(0, 0))
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if usage.CachedTokens != tc.cached || usage.InputTokens != tc.total || usage.CacheWriteTokens != tc.write || usage.CacheWriteReported != tc.writeReported || usage.HitPercent() != tc.hit {
				t.Fatalf("usage = %+v (hit %d), want cached=%d total=%d write=%d reported=%v hit=%d", usage, usage.HitPercent(), tc.cached, tc.total, tc.write, tc.writeReported, tc.hit)
			}
		})
	}
}

func TestCacheUsageAccumulatorMergesAnthropicStreamEvents(t *testing.T) {
	var acc cacheUsageAccumulator
	acc.absorbJSON([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":300}}}`))
	acc.absorbJSON([]byte(`{"type":"message_delta","usage":{"output_tokens":50}}`))
	usage, ok := acc.promptCacheUsage("acct_a", time.Unix(0, 0))
	if !ok {
		t.Fatal("expected usage")
	}
	if usage.CachedTokens != 300 || usage.InputTokens != 420 || usage.CacheWriteTokens != 20 {
		t.Fatalf("usage = %+v", usage)
	}
}

func parseUsageBodyForTest(t *testing.T, mode usageBodyMode, chunks [][]byte) (PromptCacheUsage, bool) {
	t.Helper()
	var got PromptCacheUsage
	found := false
	parser := &cacheUsageParser{
		mode:      mode,
		accountID: "acct_a",
		now:       func() time.Time { return time.Unix(1, 0) },
		onUsage:   func(u PromptCacheUsage) { got = u; found = true },
	}
	for _, chunk := range chunks {
		parser.feed(chunk)
	}
	parser.complete()
	return got, found
}

func splitBytes(body []byte, rng *rand.Rand) [][]byte {
	var chunks [][]byte
	for len(body) > 0 {
		n := 1 + rng.Intn(17)
		if n > len(body) {
			n = len(body)
		}
		chunks = append(chunks, body[:n])
		body = body[n:]
	}
	return chunks
}

func sseBody(events ...string) []byte {
	var b strings.Builder
	for _, event := range events {
		b.WriteString("data: ")
		b.WriteString(event)
		b.WriteString("\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return []byte(b.String())
}

func TestCacheUsageParserSplitInvariant(t *testing.T) {
	check := func(seed int64, cached, write, input uint16) bool {
		inputTokens := int(input)%5000 + 1
		cacheRead := int(cached) % 5000
		cacheWrite := int(write) % 5000
		anthropicStart, _ := json.Marshal(map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"usage": map[string]any{
					"input_tokens":                inputTokens,
					"cache_creation_input_tokens": cacheWrite,
					"cache_read_input_tokens":     cacheRead,
				},
			},
		})
		anthropicDelta := []byte(`{"type":"message_delta","usage":{"output_tokens":12}}`)
		sse := sseBody(string(anthropicStart), string(anthropicDelta))
		wholeSSE, wholeOK := parseUsageBodyForTest(t, usageBodySSE, [][]byte{sse})
		splitSSE, splitOK := parseUsageBodyForTest(t, usageBodySSE, splitBytes(sse, rand.New(rand.NewSource(seed))))
		if wholeOK != splitOK || wholeSSE.CachedTokens != splitSSE.CachedTokens || wholeSSE.InputTokens != splitSSE.InputTokens || wholeSSE.CacheWriteTokens != splitSSE.CacheWriteTokens {
			return false
		}
		openaiPayload, _ := json.Marshal(map[string]any{
			"usage": map[string]any{
				"prompt_tokens":         inputTokens + cacheRead,
				"prompt_tokens_details": map[string]any{"cached_tokens": cacheRead},
			},
		})
		wholeJSON, wholeJSONOK := parseUsageBodyForTest(t, usageBodyJSON, [][]byte{openaiPayload})
		splitJSON, splitJSONOK := parseUsageBodyForTest(t, usageBodyJSON, splitBytes(openaiPayload, rand.New(rand.NewSource(seed+1))))
		return wholeJSONOK == splitJSONOK && wholeJSON.CachedTokens == splitJSON.CachedTokens && wholeJSON.InputTokens == splitJSON.InputTokens
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 150}); err != nil {
		t.Fatal(err)
	}
}

func TestCacheUsageParserIgnoresTruncatedBody(t *testing.T) {
	var called bool
	parser := &cacheUsageParser{
		mode:      usageBodyJSON,
		accountID: "acct_a",
		now:       func() time.Time { return time.Unix(1, 0) },
		onUsage:   func(PromptCacheUsage) { called = true },
	}
	parser.feed([]byte(`{"usage":{"prompt_tokens":100,`))
	parser.complete()
	if called {
		t.Fatal("partial body should not report usage")
	}
}

func TestCacheUsageParserMultilineSSEData(t *testing.T) {
	body := []byte(": comment\nevent: message\ndata: {\"usage\":\ndata: {\"prompt_tokens\":100,\"prompt_tokens_details\":{\"cached_tokens\":50}}}\n\ndata: [DONE]\n\n")
	usage, ok := parseUsageBodyForTest(t, usageBodySSE, [][]byte{body})
	if !ok || usage.CachedTokens != 50 || usage.InputTokens != 100 {
		t.Fatalf("usage = %+v, ok=%v", usage, ok)
	}
}

func TestCacheUsageParserSSEWithoutTrailingNewline(t *testing.T) {
	body := []byte(`data: {"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":50}}}`)
	usage, ok := parseUsageBodyForTest(t, usageBodySSE, [][]byte{body})
	if !ok || usage.CachedTokens != 50 || usage.InputTokens != 100 {
		t.Fatalf("usage = %+v, ok=%v", usage, ok)
	}
}

func TestUsageTapBodyCloseWithoutEOFDoesNotReport(t *testing.T) {
	var called bool
	parser := &cacheUsageParser{
		mode:      usageBodySSE,
		accountID: "acct_a",
		now:       func() time.Time { return time.Unix(1, 0) },
		onUsage:   func(PromptCacheUsage) { called = true },
	}
	body := &usageTapBody{
		body:   io.NopCloser(strings.NewReader("data: {\"usage\":{\"prompt_tokens\":100,\"prompt_tokens_details\":{\"cached_tokens\":50}}}\n\n")),
		parser: parser,
	}
	buf := make([]byte, 8)
	if _, err := body.Read(buf); err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("closed body without EOF should not report usage")
	}
}

func TestProxyReportsPromptCacheUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/inference/go/openai/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = io.WriteString(gz, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
			_ = gz.Flush()
			_, _ = io.WriteString(gz, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9400,\"prompt_tokens_details\":{\"cached_tokens\":6800}}}\n\n")
			_, _ = io.WriteString(gz, "data: [DONE]\n\n")
			_ = gz.Close()
		case "/inference/go/anthropic/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = io.WriteString(gz, `{"usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":6000}}`)
			_ = gz.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	events := make(chan PromptCacheUsage, 4)
	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
		OnPromptCache:   func(u PromptCacheUsage) { events <- u },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gateway.SetAccounts([]Account{{ID: "acct_a", APIKey: "oc_sk_key_a"}})
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})

	send := func(path, body string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		return string(data)
	}

	chatBody := send("/v1/chat/completions", `{"model":"glm-5.3","messages":[{"role":"user","content":"hello"}]}`)
	if !strings.Contains(chatBody, "data: [DONE]") || !strings.Contains(chatBody, `"cached_tokens":6800`) {
		t.Fatalf("chat response body changed: %q", chatBody)
	}
	select {
	case got := <-events:
		if got.AccountID != "acct_a" || got.CachedTokens != 6800 || got.InputTokens != 9400 || got.HitPercent() != 72 {
			t.Fatalf("chat usage = %+v (hit %d)", got, got.HitPercent())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chat usage")
	}

	anthropicBody := send("/v1/messages", `{"model":"claude","messages":[{"role":"user","content":"hello"}]}`)
	if !strings.Contains(anthropicBody, `"cache_read_input_tokens":6000`) {
		t.Fatalf("anthropic response body changed: %q", anthropicBody)
	}
	select {
	case got := <-events:
		if got.AccountID != "acct_a" || got.CachedTokens != 6000 || got.InputTokens != 9000 || got.CacheWriteTokens != 2000 || got.HitPercent() != 67 {
			t.Fatalf("anthropic usage = %+v (hit %d)", got, got.HitPercent())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for anthropic usage")
	}
}

func TestUsagePathAndMode(t *testing.T) {
	if !usageResponsePath("/inference/go/openai/v1/chat/completions") || !usageResponsePath("/inference/go/anthropic/v1/messages") || !usageResponsePath("/inference/go/openai/v1/responses") {
		t.Fatal("expected usage paths")
	}
	if usageResponsePath("/inference/go/v1/models") || usageResponsePath("/inference/go/anthropic/v1/messages/count_tokens") {
		t.Fatal("unexpected usage path")
	}
	if usageResponseMode("text/event-stream; charset=utf-8") != usageBodySSE || usageResponseMode("application/json") != usageBodyJSON || usageResponseMode("text/html") != usageBodyNone {
		t.Fatal("unexpected usage response mode")
	}
}

func TestProxySkipsUsageOnErrorStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom","usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":50}}}`)
	}))
	defer upstream.Close()
	events := make(chan PromptCacheUsage, 4)
	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
		OnPromptCache:   func(u PromptCacheUsage) { events <- u },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gateway.SetAccounts([]Account{{ID: "acct_a", APIKey: "oc_sk_key_a"}})
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})
	req, _ := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+"/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	select {
	case got := <-events:
		t.Fatalf("error response reported usage: %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
}

type forcedGzipTransport struct {
	base http.RoundTripper
}

func (t forcedGzipTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.Header.Set("Accept-Encoding", "gzip")
	return t.base.RoundTrip(cloned)
}

func TestProxyDecompressesGzipWithCustomTransport(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, `{"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":50}}}`)
		_ = gz.Close()
	}))
	defer upstream.Close()
	events := make(chan PromptCacheUsage, 2)
	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
		Transport:       forcedGzipTransport{base: http.DefaultTransport},
		OnPromptCache:   func(u PromptCacheUsage) { events <- u },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gateway.SetAccounts([]Account{{ID: "acct_a", APIKey: "oc_sk_key_a"}})
	if err := gateway.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	})
	req, _ := http.NewRequest(http.MethodPost, "http://"+gateway.Addr()+"/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if resp.Header.Get("Content-Encoding") != "" || !strings.Contains(string(data), `"prompt_tokens":100`) {
		t.Fatalf("response not transparently decompressed: encoding=%q body=%q", resp.Header.Get("Content-Encoding"), data)
	}
	select {
	case got := <-events:
		if got.CachedTokens != 50 || got.InputTokens != 100 || got.HitPercent() != 50 {
			t.Fatalf("usage = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for usage")
	}
}
