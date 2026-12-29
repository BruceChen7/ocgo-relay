package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func BenchmarkRouterResolveHit(b *testing.B) {
	router := NewRouter(nil, nil)
	router.SetAccounts([]Account{
		{ID: "acct_a", APIKey: "oc_sk_key_a"},
		{ID: "acct_b", APIKey: "oc_sk_key_b"},
	})
	router.Resolve("bench-session")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := router.Resolve("bench-session"); !ok {
			b.Fatal("resolve failed")
		}
	}
}

func BenchmarkProxyChatCompletions(b *testing.B) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok","choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer upstream.Close()

	gateway, err := New(Config{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstream.URL + "/inference/go",
	})
	if err != nil {
		b.Fatal(err)
	}
	gateway.SetAccounts([]Account{
		{ID: "acct_a", APIKey: "oc_sk_key_a"},
		{ID: "acct_b", APIKey: "oc_sk_key_b"},
	})
	if err := gateway.Start(); err != nil {
		b.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = gateway.Stop(ctx)
	}()

	client := &http.Client{Transport: &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 64,
	}}
	defer client.CloseIdleConnections()
	url := "http://" + gateway.Addr() + "/chat/completions"
	payload := `{"model":"glm-5.3","messages":[{"role":"user","content":"hello"}]}`

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(payload))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-opencode-session", "bench-session")
		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}
