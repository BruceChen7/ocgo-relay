package proxy

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const maxSessionProbeBytes = 4 << 20

type sessionProbe struct {
	SessionID      string `json:"session_id"`
	ConversationID string `json:"conversation_id"`
	PromptCacheKey string `json:"prompt_cache_key"`
	Metadata       struct {
		SessionID      string `json:"session_id"`
		ConversationID string `json:"conversation_id"`
	} `json:"metadata"`
	Messages []chatMessage   `json:"messages"`
	Input    json.RawMessage `json:"input"`
}

type chatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// SessionIDFor derives a stable OpenCode Go session identifier for a request body.
func SessionIDFor(body []byte) string {
	var probe sessionProbe
	if len(body) > 0 && json.Unmarshal(body, &probe) == nil {
		for _, seed := range []string{
			probe.Metadata.SessionID,
			probe.SessionID,
			probe.Metadata.ConversationID,
			probe.ConversationID,
			probe.PromptCacheKey,
		} {
			if s := strings.TrimSpace(seed); s != "" {
				return stableSession("id:" + s)
			}
		}
		if text := firstUserText(&probe); text != "" {
			return stableSession("msg:" + text)
		}
	}
	return randomSession()
}

func firstUserText(probe *sessionProbe) string {
	for _, message := range probe.Messages {
		if strings.EqualFold(message.Role, "user") {
			if text := contentText(message.Content); text != "" {
				return text
			}
		}
	}
	if len(probe.Input) == 0 {
		return ""
	}
	var plain string
	if json.Unmarshal(probe.Input, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	var items []chatMessage
	if json.Unmarshal(probe.Input, &items) == nil {
		for _, item := range items {
			if item.Role == "" || strings.EqualFold(item.Role, "user") {
				if text := contentText(item.Content); text != "" {
					return text
				}
			}
		}
	}
	return contentText(probe.Input)
}

func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, part := range parts {
			if part.Text == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part.Text)
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}

func stableSession(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "ses_" + hex.EncodeToString(sum[:5])
}

func randomSession() string {
	var buf [5]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "ses_0000000000"
	}
	return "ses_" + hex.EncodeToString(buf[:])
}

// prepareSessionRoute ensures an upstream x-opencode-session header and returns the sticky routing key.
func prepareSessionRoute(r *http.Request) string {
	root := strings.TrimSpace(r.Header.Get("x-ocgo-session"))
	clientSession := strings.TrimSpace(r.Header.Get("x-opencode-session"))
	if root != "" && clientSession != "" {
		return root
	}
	nativeSession := ""
	if clientSession == "" {
		for _, name := range []string{"session-id", "x-session-id", "x-session-affinity"} {
			if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
				nativeSession = value
				break
			}
		}
	}
	generated := ""
	if clientSession == "" {
		if nativeSession != "" {
			generated = stableSession("native:" + nativeSession)
		} else {
			var body []byte
			ct := strings.ToLower(r.Header.Get("Content-Type"))
			if r.Body != nil && r.ContentLength <= maxSessionProbeBytes && (ct == "" || strings.Contains(ct, "json")) {
				body = peekAndRestoreBody(r, maxSessionProbeBytes)
			}
			generated = SessionIDFor(body)
		}
		r.Header.Set("x-opencode-session", generated)
	}
	if root != "" {
		return root
	}
	if clientSession != "" {
		return clientSession
	}
	if nativeSession != "" {
		return nativeSession
	}
	return generated
}

// peekAndRestoreBody reads up to limit bytes of the request body and restores the full stream.
func peekAndRestoreBody(r *http.Request, limit int64) []byte {
	original := r.Body
	data, err := io.ReadAll(io.LimitReader(original, limit+1))
	r.Body = &replayReadCloser{Reader: io.MultiReader(bytes.NewReader(data), original), Closer: original}
	if err != nil {
		return data
	}
	if int64(len(data)) > limit {
		return data[:limit]
	}
	return data
}

type replayReadCloser struct {
	io.Reader
	io.Closer
}
