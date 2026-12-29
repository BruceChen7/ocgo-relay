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
