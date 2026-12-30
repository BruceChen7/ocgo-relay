package proxy

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func TestSessionIDForExplicitFields(t *testing.T) {
	cases := []string{
		`{"session_id":"abc","messages":[{"role":"user","content":"hi"}]}`,
		`{"metadata":{"session_id":"abc"},"messages":[]}`,
		`{"conversation_id":"abc"}`,
		`{"metadata":{"conversation_id":"abc"}}`,
		`{"prompt_cache_key":"abc"}`,
	}
	var want string
	for _, body := range cases {
		got := SessionIDFor([]byte(body))
		if !strings.HasPrefix(got, "ses_") || len(got) != len("ses_")+10 {
			t.Fatalf("session for %s = %q", body, got)
		}
		if want == "" {
			want = got
		} else if got != want {
			t.Errorf("session for explicit id %q = %q, want %q", body, got, want)
		}
	}
}

func TestSessionIDForMessageFormats(t *testing.T) {
	chat := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"explain the bug"}]}`
	blocks := `{"messages":[{"role":"user","content":[{"type":"text","text":"explain the bug"}]}]}`
	responsesString := `{"input":"explain the bug"}`
	responsesArray := `{"input":[{"role":"user","content":[{"type":"input_text","text":"explain the bug"}]}]}`

	want := SessionIDFor([]byte(chat))
	for _, body := range []string{blocks, responsesString, responsesArray} {
		if got := SessionIDFor([]byte(body)); got != want {
			t.Errorf("session for %s = %q, want %q", body, got, want)
		}
	}
	other := SessionIDFor([]byte(`{"messages":[{"role":"user","content":"another task"}]}`))
	if other == want {
		t.Errorf("different first message produced same session %q", want)
	}
}

func TestSessionIDForFallbackIsRandom(t *testing.T) {
	a := SessionIDFor([]byte(`not json`))
	b := SessionIDFor([]byte(`not json`))
	if a == b {
		t.Errorf("fallback should not be deterministic: %q", a)
	}
}

func TestSessionIDForExplicitPrecedenceAndTrim(t *testing.T) {
	body := `{"session_id":"plain","conversation_id":"conv","prompt_cache_key":"cache","metadata":{"session_id":"meta","conversation_id":"meta-conv"}}`
	if got, want := SessionIDFor([]byte(body)), stableSession("id:meta"); got != want {
		t.Fatalf("metadata.session_id should win: %q, want %q", got, want)
	}
	body = `{"session_id":" plain ","conversation_id":"conv","prompt_cache_key":"cache"}`
	if got, want := SessionIDFor([]byte(body)), stableSession("id:plain"); got != want {
		t.Fatalf("session_id should win over conversation_id: %q, want %q", got, want)
	}
	body = `{"conversation_id":"conv","prompt_cache_key":"cache"}`
	if got, want := SessionIDFor([]byte(body)), stableSession("id:conv"); got != want {
		t.Fatalf("conversation_id should win over prompt_cache_key: %q, want %q", got, want)
	}
	body = `{"prompt_cache_key":" cache "}`
	if got, want := SessionIDFor([]byte(body)), stableSession("id:cache"); got != want {
		t.Fatalf("prompt_cache_key hash = %q, want %q", got, want)
	}
}

func TestSessionIDForMessageParsing(t *testing.T) {
	want := stableSession("msg:task")
	cases := []string{
		`{"messages":[{"role":"system","content":"system prompt that should be skipped"},{"role":"user","content":" task "}]}`,
		`{"messages":[{"content":"task","role":"user"}]}`,
		`{"messages":[{"role":"assistant","content":"assistant answer"},{"role":"user","content":[{"type":"text","text":"task"}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":""},{"type":"text","text":" task "}]}]}`,
		`{"input":[{"role":"assistant","content":"skip"},{"role":"user","content":"task"}]}`,
	}
	for _, body := range cases {
		if got := SessionIDFor([]byte(body)); got != want {
			t.Errorf("SessionIDFor(%s) = %q, want %q", body, got, want)
		}
	}

	escaped := `{"messages":[{"role":"user","content":"line one\nline \"two\""}]}`
	if got, want := SessionIDFor([]byte(escaped)), stableSession("msg:line one\nline \"two\""); got != want {
		t.Fatalf("escaped content hash = %q, want %q", got, want)
	}
}

func TestSessionIDForInputContentParts(t *testing.T) {
	body := `{"input":[{"type":"input_text","text":"first"},{"type":"input_text","text":"second"}]}`
	if got, want := SessionIDFor([]byte(body)), stableSession("msg:first\nsecond"); got != want {
		t.Fatalf("content parts hash = %q, want %q", got, want)
	}
	plain := `{"input":" first "}`
	if got, want := SessionIDFor([]byte(plain)), stableSession("msg:first"); got != want {
		t.Fatalf("plain input hash = %q, want %q", got, want)
	}
}

type testPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func randomJSON(rng *rand.Rand, texts []string) (raw string, rendered string) {
	v := texts[rng.Intn(len(texts))]
	switch rng.Intn(4) {
	case 0:
		b, _ := json.Marshal(v)
		return string(b), strings.TrimSpace(v)
	case 1:
		parts := make([]testPart, 0, 2)
		nonEmpty := make([]string, 0, 2)
		for j := 0; j < rng.Intn(2)+1; j++ {
			text := texts[rng.Intn(len(texts))]
			parts = append(parts, testPart{Type: "text", Text: text})
			if text != "" {
				nonEmpty = append(nonEmpty, text)
			}
		}
		b, _ := json.Marshal(parts)
		return string(b), strings.TrimSpace(strings.Join(nonEmpty, "\n"))
	case 2:
		return "null", ""
	default:
		return `""`, ""
	}
}

func randomMessage(rng *rand.Rand, texts []string, allowEmptyRole bool) (raw string, role string, rendered string) {
	roles := []string{"system", "assistant", "user", "USER", "developer"}
	role = roles[rng.Intn(len(roles))]
	if allowEmptyRole && rng.Intn(4) == 0 {
		role = ""
	}
	var contentRaw string
	contentRaw, rendered = randomJSON(rng, texts)
	roleRaw, _ := json.Marshal(role)
	if rng.Intn(2) == 0 {
		raw = fmt.Sprintf(`{"role":%s,"content":%s,"name":"ignored"}`, roleRaw, contentRaw)
	} else {
		raw = fmt.Sprintf(`{"content":%s,"role":%s}`, contentRaw, roleRaw)
	}
	return raw, role, rendered
}

func randomMessages(rng *rand.Rand, texts []string) (raw string, firstUser string) {
	count := rng.Intn(3)
	items := make([]string, 0, count)
	for i := 0; i < count; i++ {
		item, role, rendered := randomMessage(rng, texts, false)
		items = append(items, item)
		if firstUser == "" && strings.EqualFold(role, "user") && rendered != "" {
			firstUser = rendered
		}
	}
	return "[" + strings.Join(items, ",") + "]", firstUser
}

func randomInput(rng *rand.Rand, texts []string) (raw string, text string, present bool) {
	switch rng.Intn(6) {
	case 0:
		return "", "", false
	case 1:
		v := texts[rng.Intn(len(texts))]
		b, _ := json.Marshal(v)
		return string(b), strings.TrimSpace(v), true
	case 2:
		count := rng.Intn(3)
		items := make([]string, 0, count)
		first := ""
		for i := 0; i < count; i++ {
			item, role, rendered := randomMessage(rng, texts, true)
			items = append(items, item)
			if first == "" && (role == "" || strings.EqualFold(role, "user")) && rendered != "" {
				first = rendered
			}
		}
		return "[" + strings.Join(items, ",") + "]", first, true
	case 3:
		count := rng.Intn(3)
		parts := make([]testPart, 0, count)
		nonEmpty := make([]string, 0, count)
		for i := 0; i < count; i++ {
			v := texts[rng.Intn(len(texts))]
			parts = append(parts, testPart{Type: "input_text", Text: v})
			if v != "" {
				nonEmpty = append(nonEmpty, v)
			}
		}
		b, _ := json.Marshal(parts)
		return string(b), strings.TrimSpace(strings.Join(nonEmpty, "\n")), true
	case 4:
		return "[]", "", true
	default:
		return "{}", "", true
	}
}

func randomID(rng *rand.Rand) string {
	values := []string{"", " ", "id-1", "  id 2  ", "中文-id", "a\"b", "\tline\n"}
	return values[rng.Intn(len(values))]
}

func makeRandomSessionBody(rng *rand.Rand, texts []string) (string, string) {
	present := func() bool { return rng.Intn(10) < 8 }
	metaSession := randomID(rng)
	sessionID := randomID(rng)
	metaConv := randomID(rng)
	conversationID := randomID(rng)
	hasMetaSession, hasSessionID := present(), present()
	hasMetaConv, hasConversationID, hasCache := present(), present(), present()
	cache := randomID(rng)
	if !hasMetaSession {
		metaSession = ""
	}
	if !hasSessionID {
		sessionID = ""
	}
	if !hasMetaConv {
		metaConv = ""
	}
	if !hasConversationID {
		conversationID = ""
	}
	if !hasCache {
		cache = ""
	}

	messagesRaw, messagesText := randomMessages(rng, texts)
	hasMessages := rng.Intn(10) < 8
	if !hasMessages {
		messagesRaw, messagesText = "", ""
	}
	inputRaw, inputText, hasInput := randomInput(rng, texts)

	trimmedIDs := func() string {
		for _, v := range []string{metaSession, sessionID, metaConv, conversationID, cache} {
			if s := strings.TrimSpace(v); s != "" {
				return "id:" + s
			}
		}
		return ""
	}
	seed := trimmedIDs()
	if seed == "" && messagesText != "" {
		seed = "msg:" + messagesText
	}
	if seed == "" && inputText != "" {
		seed = "msg:" + inputText
	}
	if seed == "" {
		hasSessionID = true
		sessionID = " forced-id "
		seed = "id:forced-id"
	}

	fields := []string{
		`"model":"glm-5.3"`,
		`"stream":false`,
		`"extra":{"ignored":[1,2,3]}`,
	}
	if hasMetaSession || hasMetaConv {
		fields = append(fields, fmt.Sprintf(`"metadata":{"session_id":%s,"conversation_id":%s,"user_id":"u"}`, mustJSON(metaSession), mustJSON(metaConv)))
	}
	if hasSessionID {
		fields = append(fields, `"session_id":`+mustJSON(sessionID))
	}
	if hasConversationID {
		fields = append(fields, `"conversation_id":`+mustJSON(conversationID))
	}
	if hasCache {
		fields = append(fields, `"prompt_cache_key":`+mustJSON(cache))
	}
	if hasMessages {
		fields = append(fields, `"messages":`+messagesRaw)
	}
	if hasInput {
		fields = append(fields, `"input":`+inputRaw)
	}
	rng.Shuffle(len(fields), func(i, j int) { fields[i], fields[j] = fields[j], fields[i] })
	return seed, "{" + strings.Join(fields, ",") + "}"
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestSessionIDForRandomizedBodies(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	texts := []string{"", "  ", "task", "  padded  ", "line1\nline2", "quote \"q\"", "中文任务", "slash\\back"}
	for i := 0; i < 300; i++ {
		seed, body := makeRandomSessionBody(rng, texts)
		if !json.Valid([]byte(body)) {
			t.Fatalf("generator produced invalid json: %s", body)
		}
		got := SessionIDFor([]byte(body))
		want := stableSession(seed)
		if got != want {
			t.Fatalf("case %d\nbody: %s\ngot: %s want: %s seed: %q", i, body, got, want, seed)
		}
	}
}

func TestSessionIDForEdgeShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty", ``},
		{"whitespace", " \n\t "},
		{"not object", `[]`},
		{"null", `null`},
		{"bad type session_id", `{"session_id":123,"messages":[{"role":"user","content":"hi"}]}`},
		{"bad type messages", `{"messages":"not-an-array","input":"fallback"}`},
		{"bad type metadata", `{"metadata":{"session_id":123},"messages":[{"role":"user","content":"hi"}]}`},
		{"nested metadata", `{"metadata":{"session_id":"m","extra":{"x":[1,{"y":true}]}}}`},
		{"deep unknown fields", `{"extra":{"a":{"b":{"c":[1,2,{"d":"` + strings.Repeat("z", 1000) + `"}]}}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SessionIDFor([]byte(tc.body))
			if !strings.HasPrefix(got, "ses_") || len(got) != len("ses_")+10 {
				t.Fatalf("SessionIDFor(%q) = %q", tc.body, got)
			}
		})
	}
}

func FuzzSessionIDFor(f *testing.F) {
	seeds := []string{
		``,
		`not json`,
		`{"session_id":"abc"}`,
		`{"metadata":{"conversation_id":"m"}}`,
		`{"messages":[{"role":"user","content":"hello"}]}`,
		`{"messages":[{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"role":"user"}]}`,
		`{"input":[{"type":"input_text","text":"a"}]}`,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 256<<10 {
			t.Skip()
		}
		got := SessionIDFor(body)
		if !strings.HasPrefix(got, "ses_") || len(got) != len("ses_")+10 {
			t.Fatalf("invalid session id %q for %q", got, body)
		}
	})
}
