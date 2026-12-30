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

type sessionIDs struct {
	SessionID      string      `json:"session_id"`
	ConversationID string      `json:"conversation_id"`
	PromptCacheKey string      `json:"prompt_cache_key"`
	Metadata       sessionMeta `json:"metadata"`
}

type sessionMeta struct {
	SessionID      string `json:"session_id"`
	ConversationID string `json:"conversation_id"`
}

// SessionIDFor derives a stable OpenCode Go session identifier for a request body.
func SessionIDFor(body []byte) string {
	if len(body) == 0 || !json.Valid(body) {
		return randomSession()
	}
	ids, messagesText, inputText := probeSessionBody(body)
	for _, seed := range []string{
		ids.Metadata.SessionID,
		ids.SessionID,
		ids.Metadata.ConversationID,
		ids.ConversationID,
		ids.PromptCacheKey,
	} {
		if s := strings.TrimSpace(seed); s != "" {
			return stableSession("id:" + s)
		}
	}
	if messagesText != "" {
		return stableSession("msg:" + messagesText)
	}
	if inputText != "" {
		return stableSession("msg:" + inputText)
	}
	return randomSession()
}

func hasExplicitID(ids sessionIDs) bool {
	for _, seed := range []string{
		ids.Metadata.SessionID,
		ids.SessionID,
		ids.Metadata.ConversationID,
		ids.ConversationID,
		ids.PromptCacheKey,
	} {
		if strings.TrimSpace(seed) != "" {
			return true
		}
	}
	return false
}

func probeSessionBody(data []byte) (sessionIDs, string, string) {
	var ids sessionIDs
	messagesText := ""
	inputText := ""
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return ids, "", ""
	}
	i++
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == '}' {
			return ids, messagesText, inputText
		}
		if data[i] == ',' {
			i++
			continue
		}
		if data[i] != '"' {
			return ids, messagesText, inputText
		}
		keyEnd := scanJSONString(data, i)
		key := decodeJSONString(data[i:keyEnd])
		i = skipJSONSpace(data, keyEnd)
		if i >= len(data) || data[i] != ':' {
			return ids, messagesText, inputText
		}
		i = skipJSONSpace(data, i+1)
		valueStart := i
		switch key {
		case "session_id":
			ids.SessionID = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		case "conversation_id":
			ids.ConversationID = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		case "prompt_cache_key":
			ids.PromptCacheKey = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		case "metadata":
			valueEnd := scanJSONValue(data, valueStart)
			var meta sessionMeta
			if json.Unmarshal(data[valueStart:valueEnd], &meta) == nil {
				ids.Metadata = meta
			}
			i = valueEnd
		case "messages":
			valueEnd := scanJSONValue(data, valueStart)
			if messagesText == "" && !hasExplicitID(ids) {
				messagesText = firstUserFromMessages(data[valueStart:valueEnd])
			}
			i = valueEnd
		case "input":
			valueEnd := scanJSONValue(data, valueStart)
			if inputText == "" && messagesText == "" && !hasExplicitID(ids) {
				inputText = firstUserFromInput(data[valueStart:valueEnd])
			}
			i = valueEnd
		default:
			i = scanJSONValue(data, valueStart)
		}
	}
}

func firstUserFromMessages(data []byte) string {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '[' {
		return ""
	}
	i++
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == ']' {
			return ""
		}
		if data[i] == ',' {
			i++
			continue
		}
		if data[i] != '{' {
			i = scanJSONValue(data, i)
			continue
		}
		role, contentStart, contentEnd, next := scanMessageObject(data, i)
		i = next
		if contentStart >= 0 && strings.EqualFold(role, "user") {
			if text := contentTextSlice(data[contentStart:contentEnd]); text != "" {
				return text
			}
		}
	}
}

func scanMessageObject(data []byte, i int) (role string, contentStart, contentEnd, next int) {
	contentStart, contentEnd = -1, -1
	i++
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == '}' {
			return role, contentStart, contentEnd, i + 1
		}
		if data[i] == ',' {
			i++
			continue
		}
		if data[i] != '"' {
			i = scanJSONValue(data, i)
			continue
		}
		keyEnd := scanJSONString(data, i)
		key := decodeJSONString(data[i:keyEnd])
		i = skipJSONSpace(data, keyEnd)
		if i >= len(data) || data[i] != ':' {
			return role, contentStart, contentEnd, i
		}
		i = skipJSONSpace(data, i+1)
		valueStart := i
		switch key {
		case "role":
			role = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		case "content":
			valueEnd := scanJSONValue(data, valueStart)
			if role == "" || strings.EqualFold(role, "user") {
				contentStart, contentEnd = valueStart, valueEnd
			}
			i = valueEnd
		default:
			i = scanJSONValue(data, valueStart)
		}
	}
}

func firstUserFromInput(data []byte) string {
	i := skipJSONSpace(data, 0)
	if i >= len(data) {
		return ""
	}
	if data[i] == '"' {
		return strings.TrimSpace(readJSONString(data, i))
	}
	if data[i] != '[' {
		return ""
	}
	i++
	firstMessage := ""
	var parts strings.Builder
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == ']' {
			break
		}
		if data[i] == ',' {
			i++
			continue
		}
		if data[i] != '{' {
			i = scanJSONValue(data, i)
			continue
		}
		role, contentStart, contentEnd, text, next := scanInputObject(data, i)
		i = next
		if firstMessage == "" && contentStart >= 0 && (role == "" || strings.EqualFold(role, "user")) {
			if content := contentTextSlice(data[contentStart:contentEnd]); content != "" {
				firstMessage = content
			}
		}
		if text != "" {
			if parts.Len() > 0 {
				parts.WriteByte('\n')
			}
			parts.WriteString(text)
		}
	}
	if firstMessage != "" {
		return firstMessage
	}
	return strings.TrimSpace(parts.String())
}

func scanInputObject(data []byte, i int) (role string, contentStart, contentEnd int, text string, next int) {
	contentStart, contentEnd = -1, -1
	i++
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == '}' {
			return role, contentStart, contentEnd, text, i + 1
		}
		if data[i] == ',' {
			i++
			continue
		}
		if data[i] != '"' {
			i = scanJSONValue(data, i)
			continue
		}
		keyEnd := scanJSONString(data, i)
		key := decodeJSONString(data[i:keyEnd])
		i = skipJSONSpace(data, keyEnd)
		if i >= len(data) || data[i] != ':' {
			return role, contentStart, contentEnd, text, i
		}
		i = skipJSONSpace(data, i+1)
		valueStart := i
		switch key {
		case "role":
			role = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		case "content":
			valueEnd := scanJSONValue(data, valueStart)
			if role == "" || strings.EqualFold(role, "user") {
				contentStart, contentEnd = valueStart, valueEnd
			}
			i = valueEnd
		case "text":
			text = readJSONString(data, valueStart)
			i = scanJSONValue(data, valueStart)
		default:
			i = scanJSONValue(data, valueStart)
		}
	}
}

func contentTextSlice(raw []byte) string {
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) {
		return ""
	}
	if raw[i] == '"' {
		return strings.TrimSpace(readJSONString(raw, i))
	}
	if raw[i] == '[' {
		var parts []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw[i:], &parts); err != nil {
			return ""
		}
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

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func scanJSONString(data []byte, i int) int {
	i++
	for i < len(data) {
		switch data[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return i
}

func scanJSONValue(data []byte, i int) int {
	i = skipJSONSpace(data, i)
	if i >= len(data) {
		return i
	}
	switch data[i] {
	case '"':
		return scanJSONString(data, i)
	case '{', '[':
		depth := 0
		for i < len(data) {
			switch data[i] {
			case '"':
				i = scanJSONString(data, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return i
	default:
		for i < len(data) {
			switch data[i] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return i
			}
			i++
		}
		return i
	}
}

func readJSONString(data []byte, i int) string {
	i = skipJSONSpace(data, i)
	if i >= len(data) || data[i] != '"' {
		return ""
	}
	end := scanJSONString(data, i)
	return decodeJSONString(data[i:end])
}

func decodeJSONString(raw []byte) string {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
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
