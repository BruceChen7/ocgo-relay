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
)

var (
	ErrInvalidKey  = errors.New("invalid API key")
	ErrNotEntitled = errors.New("key has no OpenCode Go subscription")
)

type KeyInfo struct {
	Models int
}

// ValidateKey verifies an OpenCode Go API key against the usage endpoint and counts available models.
func ValidateKey(ctx context.Context, baseURL, key string, client *http.Client) (KeyInfo, error) {
	key = strings.TrimSpace(key)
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
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return KeyInfo{}, ErrInvalidKey
	case http.StatusForbidden:
		return KeyInfo{}, ErrNotEntitled
	default:
		return KeyInfo{}, fmt.Errorf("上游返回 %d", status)
	}

	info := KeyInfo{}
	modelsURL := joinURLPath(base.Path, "/v1/models")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.Scheme+"://"+base.Host+modelsURL, nil)
	if err != nil {
		return info, nil
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return info, nil
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		var payload struct {
			Data []json.RawMessage `json:"data"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload) == nil {
			info.Models = len(payload.Data)
		}
	}
	return info, nil
}

func checkKey(ctx context.Context, client *http.Client, base *url.URL, path, key string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.Scheme+"://"+base.Host+path, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("无法连接 opencode.ai：%w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	return response.StatusCode, nil
}
