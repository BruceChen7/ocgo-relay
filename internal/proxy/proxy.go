package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultListenAddr      = "127.0.0.1:8787"
	DefaultUpstreamBaseURL = "https://opencode.ai/inference/go"
	DefaultUserAgent       = "ocgo-relay/0.1.0"
)

type Config struct {
	ListenAddr      string
	UpstreamBaseURL string
	Transport       http.RoundTripper
	Logf            func(format string, args ...any)
	OnError         func(error)
	// OnPromptCache receives prompt-cache token usage after a proxied response body finishes; it must not block.
	OnPromptCache func(PromptCacheUsage)
	Bindings      BindingStore
}

type Server struct {
	cfg      Config
	upstream *url.URL
	reverse  *httputil.ReverseProxy
	router   *Router

	opMu sync.Mutex
	mu   sync.Mutex
	srv  *http.Server
	ln   net.Listener
}

func defaultUpstreamTransport() *http.Transport {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	transport.MaxIdleConns = 128
	transport.MaxIdleConnsPerHost = 64
	transport.IdleConnTimeout = 5 * time.Minute
	transport.ForceAttemptHTTP2 = true
	return transport
}

func New(cfg Config) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if cfg.UpstreamBaseURL == "" {
		cfg.UpstreamBaseURL = DefaultUpstreamBaseURL
	}
	upstream, err := url.Parse(cfg.UpstreamBaseURL)
	if err != nil || upstream.Scheme == "" || upstream.Host == "" {
		return nil, fmt.Errorf("invalid upstream base URL %q", cfg.UpstreamBaseURL)
	}
	s := &Server{cfg: cfg, upstream: upstream}
	s.router = NewRouter(cfg.Bindings, cfg.Logf)
	transport := cfg.Transport
	if transport == nil {
		transport = defaultUpstreamTransport()
	}
	s.reverse = &httputil.ReverseProxy{
		Transport: &promptCacheTransport{
			base:    transport,
			onUsage: cfg.OnPromptCache,
			now:     time.Now,
		},
		FlushInterval: -1,
		Rewrite:       s.rewrite,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.logf("upstream error: %v", err)
			writeJSONError(w, http.StatusBadGateway, "上游请求失败："+err.Error())
		},
	}
	return s, nil
}

func (s *Server) SetAPIKey(key string) {
	if strings.TrimSpace(key) == "" {
		s.router.SetAccounts(nil)
		return
	}
	s.router.SetAccounts([]Account{NewAccount(key)})
}

func (s *Server) SetAccounts(accounts []Account) {
	s.router.SetAccounts(accounts)
}

func (s *Server) SetQuotas(quotas map[string]QuotaSnapshot) {
	s.router.SetQuotas(quotas)
}

func (s *Server) Bindings() map[string]string {
	return s.router.Bindings()
}

func (s *Server) Start() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	running := s.srv != nil
	s.mu.Unlock()
	if running {
		return nil
	}
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.mu.Lock()
	s.ln = ln
	s.srv = srv
	s.mu.Unlock()
	go func() {
		err := srv.Serve(ln)
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return
		}
		s.logf("server stopped: %v", err)
		s.mu.Lock()
		if s.srv == srv {
			s.srv = nil
			s.ln = nil
		}
		s.mu.Unlock()
		if s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
	}()
	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	srv := s.srv
	ln := s.ln
	s.mu.Unlock()
	if srv == nil {
		s.router.Flush()
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	s.mu.Lock()
	if s.srv == srv {
		s.srv = nil
		s.ln = nil
	}
	s.mu.Unlock()
	s.router.Flush()
	return err
}

func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.srv != nil
}

func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	return s.cfg.ListenAddr
}

func (s *Server) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
		return
	}
	if _, ok := upstreamPath(r.URL.Path); !ok {
		writeJSONError(w, http.StatusNotFound, "未知路径")
		return
	}
	stickyKey := ""
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		stickyKey = prepareSessionRoute(r)
	} else {
		stickyKey = strings.TrimSpace(r.Header.Get("x-ocgo-session"))
	}
	account, err := s.router.ResolveReason(stickyKey)
	if errors.Is(err, ErrAllRateLimited) {
		writeJSONError(w, http.StatusTooManyRequests, "所有已选密钥的 5 小时额度已用完，请等待重置")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "尚未配置 OpenCode Go 密钥")
		return
	}
	r.Header.Set("Authorization", "Bearer "+account.APIKey)
	r.Header.Del("x-api-key")
	r.Header.Del("x-ocgo-session")
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	s.reverse.ServeHTTP(rec, r.WithContext(withPromptCacheAccount(r.Context(), account.ID)))
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	s.logf("%s %s -> %d (%s) [%s]", r.Method, r.URL.Path, status, time.Since(start).Round(time.Millisecond), account.Suffix())
}

func (s *Server) rewrite(pr *httputil.ProxyRequest) {
	mapped, ok := upstreamPath(pr.In.URL.Path)
	if !ok {
		panic(http.ErrAbortHandler)
	}
	target := *s.upstream
	target.Path = joinURLPath(s.upstream.Path, mapped)
	target.RawPath = ""
	target.RawQuery = pr.In.URL.RawQuery
	pr.Out.URL = &target
	pr.Out.Host = s.upstream.Host
	pr.Out.Header.Set("User-Agent", DefaultUserAgent)
	if s.cfg.OnPromptCache != nil && usageResponsePath(mapped) {
		pr.Out.Header.Del("Accept-Encoding")
	}
}

func upstreamPath(path string) (string, bool) {
	switch {
	case path == "/chat/completions":
		return "/openai/v1/chat/completions", true
	case path == "/responses":
		return "/openai/v1/responses", true
	case strings.HasPrefix(path, "/models/"):
		return "/google/v1beta" + path, true
	case path == "/v1/models":
		return "/v1/models", true
	case path == "/v1/messages" || strings.HasPrefix(path, "/v1/messages/"):
		return "/anthropic" + path, true
	case strings.HasPrefix(path, "/v1/"):
		return "/openai" + path, true
	case strings.HasPrefix(path, "/anthropic/"):
		return path, true
	default:
		return "", false
	}
}

func joinURLPath(base, path string) string {
	if base == "" || base == "/" {
		return path
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(path, "/")
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":    "proxy_error",
			"message": message,
		},
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

func (s *statusRecorder) Flush() {
	if flusher, ok := s.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}
