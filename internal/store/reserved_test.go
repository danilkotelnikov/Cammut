package store

import "testing"

func TestTheNameLLMIsReservedForTheGateway(t *testing.T) {
	if err := ValidateUpstream(Upstream{Name: "llm", URL: "https://example.com/mcp", Enabled: true}); err == nil {
		t.Fatal("an MCP upstream called llm would be reachable with a scope that means the LLM gateway")
	}
	for _, reserved := range []string{"colab", "library", "memory"} {
		if err := ValidateUpstream(Upstream{Name: reserved, URL: "https://example.com/mcp", Enabled: true}); err == nil {
			t.Fatalf("an MCP upstream called %s would shadow the built-in upstream", reserved)
		}
	}
}
