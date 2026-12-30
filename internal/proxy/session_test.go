package proxy

import (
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
