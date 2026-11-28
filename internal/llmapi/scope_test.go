package llmapi

import (
	"strings"
	"testing"
)

func TestWildcardScopesDoNotOpenTheLLMRoutes(t *testing.T) {
	e := newEnv(t)
	for _, sc := range []string{"*", "*/*", "*/chat"} {
		tok := e.token(t, "wild"+strings.NewReplacer("*", "s", "/", "-").Replace(sc), sc)
		if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), chat); r.StatusCode != 403 {
			t.Errorf("scope %q must not grant LLM spend: %d", sc, r.StatusCode)
		}
	}
	tok := e.token(t, "explicit", "llm/*")
	if r, _ := e.post(t, e.gw.URL, "/v1/llm/chat/completions", bearer(tok), chat); r.StatusCode != 200 {
		t.Errorf("llm/*: %d", r.StatusCode)
	}
}
