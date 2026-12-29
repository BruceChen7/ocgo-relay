package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

var (
	ErrInvalidKey  = errors.New("invalid API key")
	ErrNotEntitled = errors.New("key has no OpenCode Go subscription")
)

type KeyInfo struct {
	Models int
}

// NormalizeAPIKey cleans whitespace, wrapping quotes and common paste artifacts from a key.
func NormalizeAPIKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "authorization:") {
		s = strings.TrimSpace(s[len("authorization:"):])
		lower = strings.ToLower(s)
	}
	if strings.HasPrefix(lower, "bearer ") {
		s = strings.TrimSpace(s[len("bearer "):])
	}
	if i := strings.LastIndex(s, "="); i >= 0 {
		rhs := strings.TrimSpace(s[i+1:])
		unquoted := strings.TrimLeft(rhs, "\"'`")
		if strings.HasPrefix(unquoted, "oc_sk_") || strings.HasPrefix(unquoted, "sk-") {
			s = rhs
		}
	}
	for len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
			s = strings.TrimSpace(s[1 : len(s)-1])
			continue
		}
		break
	}
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		s = s[1 : len(s)-1]
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff' {
			continue
		}
		b.WriteRune(r)
	}
	s = b.String()
	if i := strings.Index(s, "oc_sk_"); i > 0 {
		s = s[i:]
	}
	for _, prefix := range []string{"oc_sk_", "sk-"} {
		if strings.HasPrefix(s, prefix) {
			if j := strings.IndexFunc(s, func(r rune) bool { return !isKeyRune(r) }); j >= 0 {
				s = s[:j]
			}
			break
		}
	}
	return s
}

func isKeyRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// ValidateKey verifies an OpenCode Go API key and returns how many models are available.
func ValidateKey(ctx context.Context, baseURL, key string, client *http.Client) (KeyInfo, error) {
	key = NormalizeAPIKey(key)
	if key == "" {
		return KeyInfo{}, ErrInvalidKey
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return KeyInfo{}, fmt.Errorf("无效的上游地址：%q", baseURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	usageURL := joinURLPath(base.Path, "/v1/usage")
	status, err := checkKey(ctx, client, base, usageURL, key)
	if err != nil {
		return KeyInfo{}, err
	}
	if status == http.StatusForbidden {
		return KeyInfo{}, ErrNotEntitled
	}
	info, modelsStatus, modelsErr := fetchModels(ctx, client, base, key)
	if status == http.StatusOK {
		return info, nil
	}
	if status == http.StatusUnauthorized {
		if modelsErr == nil && modelsStatus == http.StatusOK {
			return info, nil
		}
		return KeyInfo{}, ErrInvalidKey
	}
	if modelsErr == nil && modelsStatus == http.StatusOK {
		return info, nil
	}
	return KeyInfo{}, fmt.Errorf("上游返回 %d", status)
}

func fetchModels(ctx context.Context, client *http.Client, base *url.URL, key string) (KeyInfo, int, error) {
	modelsURL := joinURLPath(base.Path, "/v1/models")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.Scheme+"://"+base.Host+modelsURL, nil)
	if err != nil {
		return KeyInfo{}, 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", DefaultUserAgent)
	response, err := client.Do(request)
	if err != nil {
		return KeyInfo{}, 0, err
	}
	defer response.Body.Close()
	info := KeyInfo{}
	if response.StatusCode == http.StatusOK {
		var payload struct {
			Data []json.RawMessage `json:"data"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload) == nil {
			info.Models = len(payload.Data)
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	}
	return info, response.StatusCode, nil
}

func checkKey(ctx context.Context, client *http.Client, base *url.URL, path, key string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.Scheme+"://"+base.Host+path, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", DefaultUserAgent)
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("无法连接 opencode.ai：%w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	return response.StatusCode, nil
}
