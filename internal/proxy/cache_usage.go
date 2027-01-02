package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PromptCacheUsage is the prompt-cache accounting of one completed upstream response.
type PromptCacheUsage struct {
	Time               time.Time
	AccountID          string
	CachedTokens       int
	CacheWriteTokens   int
	CacheWriteReported bool
	InputTokens        int
}

// HitPercent is the rounded share of input tokens served from the prompt cache.
func (u PromptCacheUsage) HitPercent() int {
	total := u.InputTokens
	if total <= 0 {
		return 0
	}
	cached := u.CachedTokens
	if cached < 0 {
		cached = 0
	}
	if cached > total {
		cached = total
	}
	return (cached*100 + total/2) / total
}

type rawCacheDetails struct {
	CachedTokens *int `json:"cached_tokens"`
}

type rawCacheUsage struct {
	PromptTokens             *int             `json:"prompt_tokens"`
	InputTokens              *int             `json:"input_tokens"`
	PromptTokensDetails      *rawCacheDetails `json:"prompt_tokens_details"`
	InputTokensDetails       *rawCacheDetails `json:"input_tokens_details"`
	CacheReadInputTokens     *int             `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int             `json:"cache_creation_input_tokens"`
}

type rawUsageHolder struct {
	Usage *rawCacheUsage `json:"usage"`
}

type rawUsageEnvelope struct {
	Usage    *rawCacheUsage  `json:"usage"`
	Response *rawUsageHolder `json:"response"`
	Message  *rawUsageHolder `json:"message"`
}

type cacheUsageAccumulator struct {
	saw            bool
	hasCacheFields bool
	writeReported  bool
	promptTokens   int
	inputTokens    int
	cachedOpenAI   int
	cacheRead      int
	cacheCreation  int
}

func (a *cacheUsageAccumulator) absorbJSON(data []byte) {
	var envelope rawUsageEnvelope
	if json.Unmarshal(data, &envelope) != nil {
		return
	}
	a.absorb(envelope.Usage)
	if envelope.Response != nil {
		a.absorb(envelope.Response.Usage)
	}
	if envelope.Message != nil {
		a.absorb(envelope.Message.Usage)
	}
}

func (a *cacheUsageAccumulator) absorb(usage *rawCacheUsage) {
	if usage == nil {
		return
	}
	a.saw = true
	if usage.PromptTokens != nil {
		a.promptTokens = max(a.promptTokens, *usage.PromptTokens)
	}
	if usage.InputTokens != nil {
		a.inputTokens = max(a.inputTokens, *usage.InputTokens)
	}
	if usage.PromptTokensDetails != nil && usage.PromptTokensDetails.CachedTokens != nil {
		a.cachedOpenAI = max(a.cachedOpenAI, *usage.PromptTokensDetails.CachedTokens)
	}
	if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens != nil {
		a.cachedOpenAI = max(a.cachedOpenAI, *usage.InputTokensDetails.CachedTokens)
	}
	if usage.CacheReadInputTokens != nil {
		a.hasCacheFields = true
		a.cacheRead = max(a.cacheRead, *usage.CacheReadInputTokens)
	}
	if usage.CacheCreationInputTokens != nil {
		a.hasCacheFields = true
		a.writeReported = true
		a.cacheCreation = max(a.cacheCreation, *usage.CacheCreationInputTokens)
	}
}

func (a *cacheUsageAccumulator) promptCacheUsage(accountID string, now time.Time) (PromptCacheUsage, bool) {
	if !a.saw {
		return PromptCacheUsage{}, false
	}
	var total, cached, write int
	if a.hasCacheFields {
		cached = a.cacheRead
		write = a.cacheCreation
		total = a.inputTokens + cached + write
	} else {
		total = a.promptTokens
		if total <= 0 {
			total = a.inputTokens
		}
		cached = a.cachedOpenAI
	}
	if total <= 0 {
		return PromptCacheUsage{}, false
	}
	if cached < 0 {
		cached = 0
	}
	if cached > total {
		cached = total
	}
	if write < 0 {
		write = 0
	}
	return PromptCacheUsage{
		Time:               now,
		AccountID:          accountID,
		CachedTokens:       cached,
		CacheWriteTokens:   write,
		CacheWriteReported: a.writeReported,
		InputTokens:        total,
	}, true
}

type usageBodyMode int

const (
	usageBodyNone usageBodyMode = iota
	usageBodyJSON
	usageBodySSE
)

// maxUsageCaptureBytes bounds per-response buffering on the proxy read path;
// larger JSON responses skip usage accounting instead of growing unbounded.
const maxUsageCaptureBytes = 4 << 20

type cacheUsageParser struct {
	acc          cacheUsageAccumulator
	mode         usageBodyMode
	accountID    string
	now          func() time.Time
	onUsage      func(PromptCacheUsage)
	sseLine      []byte
	discardLine  bool
	sseData      []byte
	sseHasData   bool
	sseDiscard   bool
	jsonBody     []byte
	jsonOverflow bool
	finishOnce   sync.Once
}

func (p *cacheUsageParser) feed(chunk []byte) {
	switch p.mode {
	case usageBodyJSON:
		if p.jsonOverflow {
			return
		}
		if len(p.jsonBody)+len(chunk) > maxUsageCaptureBytes {
			p.jsonOverflow = true
			p.jsonBody = nil
			return
		}
		p.jsonBody = append(p.jsonBody, chunk...)
	case usageBodySSE:
		for len(chunk) > 0 {
			index := bytes.IndexByte(chunk, '\n')
			if index < 0 {
				p.appendSSELine(chunk)
				break
			}
			p.appendSSELine(chunk[:index])
			if !p.discardLine {
				p.handleSSELine(p.sseLine)
			}
			p.sseLine = p.sseLine[:0]
			p.discardLine = false
			chunk = chunk[index+1:]
		}
	}
}

func (p *cacheUsageParser) appendSSELine(part []byte) {
	if p.discardLine {
		return
	}
	if len(p.sseLine)+len(part) > maxUsageCaptureBytes {
		p.sseLine = p.sseLine[:0]
		p.discardLine = true
		p.sseData = p.sseData[:0]
		p.sseHasData = false
		p.sseDiscard = true
		return
	}
	p.sseLine = append(p.sseLine, part...)
}

func (p *cacheUsageParser) handleSSELine(raw []byte) {
	line := bytes.TrimSuffix(raw, []byte("\r"))
	if len(line) == 0 {
		p.dispatchSSEEvent()
		return
	}
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := line[len("data:"):]
	if len(payload) > 0 && payload[0] == ' ' {
		payload = payload[1:]
	}
	if len(payload) == 0 {
		return
	}
	if !p.sseHasData {
		if len(payload) > maxUsageCaptureBytes {
			p.sseDiscard = true
			return
		}
		p.sseData = append(p.sseData[:0], payload...)
		p.sseHasData = true
		return
	}
	if len(p.sseData)+1+len(payload) > maxUsageCaptureBytes {
		p.sseData = p.sseData[:0]
		p.sseHasData = false
		p.sseDiscard = true
		return
	}
	p.sseData = append(p.sseData, '\n')
	p.sseData = append(p.sseData, payload...)
}

func (p *cacheUsageParser) dispatchSSEEvent() {
	discarded := p.sseDiscard
	hasData := p.sseHasData
	payload := bytes.TrimSpace(p.sseData)
	p.sseData = p.sseData[:0]
	p.sseHasData = false
	p.sseDiscard = false
	if discarded || !hasData || len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	if !bytes.Contains(payload, []byte(`"usage"`)) {
		return
	}
	p.acc.absorbJSON(payload)
}

func (p *cacheUsageParser) complete() {
	p.finishOnce.Do(func() {
		switch p.mode {
		case usageBodySSE:
			if !p.discardLine && len(p.sseLine) > 0 {
				p.handleSSELine(p.sseLine)
				p.sseLine = p.sseLine[:0]
			}
			if p.sseHasData || p.sseDiscard {
				p.dispatchSSEEvent()
			}
		case usageBodyJSON:
			if !p.jsonOverflow {
				p.acc.absorbJSON(p.jsonBody)
			}
		}
		if p.onUsage == nil {
			return
		}
		usage, ok := p.acc.promptCacheUsage(p.accountID, p.now())
		if ok {
			p.onUsage(usage)
		}
	})
}

type usageTapBody struct {
	body   io.ReadCloser
	parser *cacheUsageParser
}

func (b *usageTapBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.parser.feed(p[:n])
	}
	if err == io.EOF {
		b.parser.complete()
	}
	return n, err
}

func (b *usageTapBody) Close() error {
	return b.body.Close()
}

type gzipTapBody struct {
	gz         *gzip.Reader
	underlying io.ReadCloser
}

func (b *gzipTapBody) Read(p []byte) (int, error) {
	return b.gz.Read(p)
}

func (b *gzipTapBody) Close() error {
	gzErr := b.gz.Close()
	underlyingErr := b.underlying.Close()
	if gzErr != nil {
		return gzErr
	}
	return underlyingErr
}

type promptCacheAccountKey struct{}

func withPromptCacheAccount(ctx context.Context, accountID string) context.Context {
	return context.WithValue(ctx, promptCacheAccountKey{}, accountID)
}

type promptCacheTransport struct {
	base    http.RoundTripper
	onUsage func(PromptCacheUsage)
	now     func() time.Time
}

func (t *promptCacheTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if t.onUsage == nil || req.Method != http.MethodPost {
		return resp, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, nil
	}
	if !usageResponsePath(req.URL.Path) {
		return resp, nil
	}
	mode := usageResponseMode(resp.Header.Get("Content-Type"))
	if mode == usageBodyNone {
		return resp, nil
	}
	body := resp.Body
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "":
	case "gzip":
		gz, gzErr := gzip.NewReader(body)
		if gzErr != nil {
			return nil, gzErr
		}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		body = &gzipTapBody{gz: gz, underlying: body}
	default:
		return resp, nil
	}
	accountID, _ := req.Context().Value(promptCacheAccountKey{}).(string)
	now := t.now
	if now == nil {
		now = time.Now
	}
	parser := &cacheUsageParser{
		mode:      mode,
		accountID: accountID,
		now:       now,
		onUsage:   t.onUsage,
	}
	resp.Body = &usageTapBody{body: body, parser: parser}
	return resp, nil
}

func usageResponsePath(path string) bool {
	switch {
	case strings.HasSuffix(path, "/chat/completions"):
		return true
	case strings.HasSuffix(path, "/responses"):
		return true
	case strings.HasSuffix(path, "/messages"):
		return true
	default:
		return false
	}
}

func usageResponseMode(contentType string) usageBodyMode {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "text/event-stream") {
		return usageBodySSE
	}
	if strings.Contains(ct, "json") {
		return usageBodyJSON
	}
	return usageBodyNone
}
