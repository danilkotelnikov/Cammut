package llm

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func jm(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return m
}

func TestOpenAIToAnthropicKeepsSystemPartsAndParametersApart(t *testing.T) {
	c, err := ParseOpenAI([]byte(`{"model":"role:scribe","messages":[
	  {"role":"system","content":"You are terse."},
	  {"role":"developer","content":[{"type":"text","text":"Answer "},{"type":"text","text":"in JSON."}]},
	  {"role":"user","content":[{"type":"text","text":"Hi"},{"type":"text","text":"there"}]},
	  {"role":"assistant","content":"Hello."},
	  {"role":"user","content":"Again"}],
	  "max_tokens":100,"temperature":0.2,"top_p":0.9,"stop":"END","user":"u1"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, best, err := c.ToAnthropic(2048)
	if err != nil || best {
		t.Fatal(err, best)
	}
	m := jm(t, body)
	sys := m["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["text"] != "You are terse." || sys[1].(map[string]any)["text"] != "Answer in JSON." {
		t.Fatalf("system instructions stay separate and in order: %v", m["system"])
	}
	msgs := m["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages are not merged: %v", msgs)
	}
	first := msgs[0].(map[string]any)["content"].([]any)
	if len(first) != 2 || first[0].(map[string]any)["text"] != "Hi" || first[1].(map[string]any)["text"] != "there" {
		t.Fatalf("user parts stay separate blocks: %v", first)
	}
	if m["max_tokens"].(float64) != 100 || m["temperature"].(float64) != 0.2 || m["top_p"].(float64) != 0.9 || m["stop_sequences"].([]any)[0] != "END" {
		t.Fatalf("params: %v", m)
	}
	if _, ok := m["user"]; ok {
		t.Fatal("the OpenAI user field has no Anthropic meaning and is dropped")
	}
	noMax, _ := ParseOpenAI([]byte(`{"model":"m","messages":[{"role":"user","content":"x"}]}`))
	b2, _, _ := noMax.ToAnthropic(777)
	if jm(t, b2)["max_tokens"].(float64) != 777 {
		t.Fatal("Anthropic needs max_tokens: the default must fill it")
	}
}

func TestEveryUnsupportedShapeIsRefusedWithItsFieldName(t *testing.T) {
	cases := map[string]string{
		"image part":        `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:x"}}]}]}`,
		"n":                 `{"model":"m","messages":[{"role":"user","content":"x"}],"n":2}`,
		"logprobs":          `{"model":"m","messages":[{"role":"user","content":"x"}],"logprobs":true}`,
		"seed":              `{"model":"m","messages":[{"role":"user","content":"x"}],"seed":4}`,
		"logit_bias":        `{"model":"m","messages":[{"role":"user","content":"x"}],"logit_bias":{"1":2}}`,
		"late system":       `{"model":"m","messages":[{"role":"user","content":"x"},{"role":"system","content":"s"}]}`,
		"audio":             `{"model":"m","messages":[{"role":"user","content":"x"}],"audio":{"voice":"a"}}`,
		"non-function tool": `{"model":"m","messages":[{"role":"user","content":"x"}],"tools":[{"type":"web_search"}]}`,
		"legacy functions":  `{"model":"m","messages":[{"role":"user","content":"x"}],"functions":[{"name":"f"}]}`,
		"unknown field":     `{"model":"m","messages":[{"role":"user","content":"x"}],"chat_template_kwargs":{"a":1}}`,
		"unknown role":      `{"model":"m","messages":[{"role":"function","content":"x"}]}`,
	}
	for name, body := range cases {
		_, err := ParseOpenAI([]byte(body))
		var u ErrUnsupported
		if !errors.As(err, &u) || u.Field == "" {
			t.Errorf("%s: want ErrUnsupported with a field, got %v", name, err)
		}
	}
	// reasoning_effort has no verified Anthropic equivalent: refused before anything is sent
	c, _ := ParseOpenAI([]byte(`{"model":"m","messages":[{"role":"user","content":"x"}],"reasoning_effort":"low"}`))
	var u ErrUnsupported
	if _, _, err := c.ToAnthropic(10); !errors.As(err, &u) || u.Field != "reasoning_effort" {
		t.Fatalf("%v", err)
	}
	for name, body := range map[string]string{
		"thinking":       `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"x"}],"thinking":{"type":"enabled","budget_tokens":1024}}`,
		"image":          `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":[{"type":"image","source":{}}]}]}`,
		"server tool":    `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"x"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`,
		"top_k":          `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"x"}],"top_k":3}`,
		"thinking block": `{"model":"m","max_tokens":5,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"x","signature":"s"}]}]}`,
	} {
		if _, err := ParseAnthropic([]byte(body)); !errors.As(err, &u) {
			t.Errorf("anthropic %s: %v", name, err)
		}
	}
}

const toolConversation = `{"model":"m","messages":[
 {"role":"system","content":"S"},
 {"role":"user","content":"weather in Paris and Rome?"},
 {"role":"assistant","content":"Checking.","tool_calls":[
   {"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}},
   {"id":"call_2","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Rome\"}"}}]},
 {"role":"tool","tool_call_id":"call_1","content":"sunny"},
 {"role":"tool","tool_call_id":"call_2","content":"rain"},
 {"role":"user","content":"thanks, summarize"}],
 "tools":[{"type":"function","function":{"name":"weather","description":"get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],
 "tool_choice":{"type":"function","function":{"name":"weather"}},"parallel_tool_calls":false}`

func TestToolCallsAndResultsRoundTripBothWays(t *testing.T) {
	c1, err := ParseOpenAI([]byte(toolConversation))
	if err != nil {
		t.Fatal(err)
	}
	ab, _, err := c1.ToAnthropic(100)
	if err != nil {
		t.Fatal(err)
	}
	m := jm(t, ab)
	msgs := m["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("user, assistant(tool_use x2), user(tool_result x2), user: %d", len(msgs))
	}
	asst := msgs[1].(map[string]any)["content"].([]any)
	if len(asst) != 3 || asst[0].(map[string]any)["type"] != "text" || asst[1].(map[string]any)["type"] != "tool_use" ||
		asst[1].(map[string]any)["input"].(map[string]any)["city"] != "Paris" {
		t.Fatalf("assistant blocks: %v", asst)
	}
	res := msgs[2].(map[string]any)["content"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["tool_use_id"] != "call_1" || res[1].(map[string]any)["content"] != "rain" {
		t.Fatalf("parallel tool results share one user turn, in order: %v", res)
	}
	tc := m["tool_choice"].(map[string]any)
	if tc["type"] != "tool" || tc["name"] != "weather" || tc["disable_parallel_tool_use"] != true {
		t.Fatalf("named forced tool: %v", tc)
	}
	// and back: Anthropic -> normalized must equal the original normalized request
	c2, err := ParseAnthropic(ab)
	if err != nil {
		t.Fatal(err)
	}
	c2.Model = c1.Model
	c1.MaxTokens, c2.MaxTokens = 0, 0
	if !reflect.DeepEqual(c1, c2) {
		t.Fatalf("OpenAI -> Anthropic -> normalized is not lossless:\n%+v\n%+v", c1, c2)
	}
	// OpenAI emission from the Anthropic form returns tool messages in order
	ob, err := c2.ToOpenAI()
	if err != nil {
		t.Fatal(err)
	}
	om := jm(t, ob)["messages"].([]any)
	roles := ""
	for _, x := range om {
		roles += x.(map[string]any)["role"].(string) + ","
	}
	if roles != "system,user,assistant,tool,tool,user," {
		t.Fatalf("roles: %s", roles)
	}
	if tcs := om[2].(map[string]any)["tool_calls"].([]any); len(tcs) != 2 || tcs[0].(map[string]any)["function"].(map[string]any)["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("tool_calls: %v", tcs)
	}
	for mode, want := range map[string]string{`"auto"`: "auto", `"none"`: "none", `"required"`: "any"} {
		c, err := ParseOpenAI([]byte(`{"model":"m","messages":[{"role":"user","content":"x"}],"tool_choice":` + mode + `}`))
		if err != nil || c.ToolChoice.Mode != want {
			t.Errorf("%s: %+v %v", mode, c.ToolChoice, err)
		}
	}
}

func TestRepliesTranslateWithToolCallsStopReasonsAndHonestUsage(t *testing.T) {
	ar := []byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude","stop_reason":"tool_use",
	  "content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"toolu_1","name":"weather","input":{"city":"Paris"}}],
	  "usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":4}}`)
	r, err := ParseAnthropicReply(ar)
	if err != nil {
		t.Fatal(err)
	}
	if r.Stop != "tool_calls" || !r.Usage.Known || r.Usage.Prompt != 14 || r.Usage.CacheRead != 4 || r.Usage.Completion != 3 {
		t.Fatalf("%+v", r)
	}
	ob, err := r.ToOpenAI("role:scribe", time.Unix(5, 0))
	if err != nil {
		t.Fatal(err)
	}
	m := jm(t, ob)
	ch := m["choices"].([]any)[0].(map[string]any)
	call := ch["message"].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)
	if ch["finish_reason"] != "tool_calls" || call["function"].(map[string]any)["arguments"] != `{"city":"Paris"}` || m["model"] != "role:scribe" || m["object"] != "chat.completion" {
		t.Fatalf("%s", ob)
	}
	if u := m["usage"].(map[string]any); u["prompt_tokens"].(float64) != 14 || u["total_tokens"].(float64) != 17 {
		t.Fatalf("%v", u)
	}
	// back to Anthropic: input_tokens excludes the cached part again
	r2, _ := ParseOpenAIReply(ob)
	ab, err := r2.ToAnthropic("role:scribe")
	if err != nil {
		t.Fatal(err)
	}
	am := jm(t, ab)
	if am["stop_reason"] != "tool_use" || am["usage"].(map[string]any)["input_tokens"].(float64) != 10 {
		t.Fatalf("%s", ab)
	}
	// no usage from the provider stays unknown (not zero)
	r3, err := ParseOpenAIReply([]byte(`{"id":"x","model":"m","choices":[{"message":{"content":"hi"},"finish_reason":"length"}]}`))
	if err != nil || r3.Usage.Known || r3.Stop != "length" {
		t.Fatalf("%+v %v", r3, err)
	}
	// things that cannot be carried are errors, not silent drops
	for _, bad := range []string{
		`{"id":"m","type":"message","role":"assistant","content":[{"type":"thinking","thinking":"x","signature":"s"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		`{"id":"m","type":"message","role":"assistant","content":[{"type":"text","text":"x"}],"stop_reason":"pause_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
	} {
		if _, err := ParseAnthropicReply([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := ParseOpenAIReply([]byte(`{"choices":[{"message":{"content":"a"},"finish_reason":"stop"},{"message":{"content":"b"},"finish_reason":"stop"}]}`)); err == nil {
		t.Error("two choices cannot be carried")
	}
	var oe map[string]map[string]any
	json.Unmarshal(ErrorToOpenAI(400, "nope", "unsupported_cross_protocol"), &oe)
	if oe["error"]["code"] != "unsupported_cross_protocol" || oe["error"]["message"] != "nope" {
		t.Fatalf("%v", oe)
	}
	var ae map[string]any
	json.Unmarshal(ErrorToAnthropic(429, "slow", ""), &ae)
	if ae["type"] != "error" || ae["error"].(map[string]any)["type"] != "rate_limit_error" {
		t.Fatalf("%v", ae)
	}
}

func target(kind string, prof Profile) Target {
	return Target{Provider: Provider{ID: "p", Kind: kind, Profile: prof}, Model: Model{ProviderID: "p", ModelID: "real-model"}}
}

func TestStructuredOutputIsNativeValidatedAndHonestlyLabelled(t *testing.T) {
	req := []byte(`{"model":"role:x","messages":[{"role":"user","content":"x"}],
	 "response_format":{"type":"json_schema","json_schema":{"name":"r","strict":true,"schema":{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"],"additionalProperties":false}}}}`)
	p, err := Prepare("openai", req, target("anthropic", Profile{}), PrepOpts{Model: "claude-x", DefaultMax: 50})
	if err != nil || !p.Translated || p.Schema == nil || p.BestEffortJSON {
		t.Fatalf("%+v %v", p, err)
	}
	sent := jm(t, p.Body)
	f := sent["output_config"].(map[string]any)["format"].(map[string]any)
	if f["type"] != "json_schema" || sent["model"] != "claude-x" {
		t.Fatalf("native output_config.format expected: %s", p.Body)
	}
	good := []byte(`{"id":"m","type":"message","role":"assistant","content":[{"type":"text","text":"{\"n\":3}"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	out, u, err := Finish("openai", target("anthropic", Profile{}), p, good, "role:x", time.Unix(1, 0))
	if err != nil || !u.Known || !strings.Contains(string(out), `chat.completion`) {
		t.Fatalf("%s %v", out, err)
	}
	for name, text := range map[string]string{"wrong type": `{\"n\":\"x\"}`, "extra property": `{\"n\":1,\"z\":2}`, "not json": `sure!`, "fenced": "```json\\n{\\\"n\\\":1}\\n```"} {
		bad := []byte(`{"id":"m","type":"message","role":"assistant","content":[{"type":"text","text":"` + text + `"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
		if _, _, err := Finish("openai", target("anthropic", Profile{}), p, bad, "role:x", time.Now()); !errors.Is(err, ErrStructured) {
			t.Errorf("%s must be refused, got %v", name, err)
		}
	}
	// json_object has no native Anthropic mode: a prompt sentence, flagged best-effort, answer still checked
	jo := []byte(`{"model":"m","messages":[{"role":"user","content":"x"}],"response_format":{"type":"json_object"}}`)
	p2, err := Prepare("openai", jo, target("anthropic", Profile{}), PrepOpts{Model: "c", DefaultMax: 50})
	if err != nil || !p2.BestEffortJSON || !strings.Contains(string(p2.Body), BestEffortJSONSentence) {
		t.Fatalf("%+v %v", p2, err)
	}
	if _, _, err := Finish("openai", target("anthropic", Profile{}), p2, []byte(`{"id":"m","type":"message","role":"assistant","content":[{"type":"text","text":"[1,2]"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`), "m", time.Now()); !errors.Is(err, ErrStructured) {
		t.Fatalf("an array is not a JSON object: %v", err)
	}
	// Anthropic caller, OpenAI provider: output_config.format becomes response_format json_schema
	areq := []byte(`{"model":"m","max_tokens":9,"messages":[{"role":"user","content":"x"}],"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}}}`)
	p3, err := Prepare("anthropic", areq, target("openai", Profile{}), PrepOpts{Model: "gpt"})
	if err != nil || jm(t, p3.Body)["response_format"].(map[string]any)["type"] != "json_schema" {
		t.Fatalf("%s %v", p3.Body, err)
	}
}

func TestPassThroughChangesOnlyModelTokensAndProfileFields(t *testing.T) {
	body := []byte(`{"model":"role:x","messages":[{"role":"user","content":"x"}],"temperature":0.3,"reasoning_effort":"minimal","chat_template_kwargs":{"enable_thinking":false},"max_tokens":999999}`)
	prof := Profile{MaxTokensParam: "max_completion_tokens", DropSampling: true, ReasoningEffortFloor: "low"}
	p, err := Prepare("openai", body, target("openai", prof), PrepOpts{Model: "real-model", DefaultMax: 100, MaxCeil: 500})
	if err != nil || p.Translated || p.MaxOut != 500 {
		t.Fatalf("%+v %v", p, err)
	}
	m := jm(t, p.Body)
	if m["model"] != "real-model" || m["max_completion_tokens"].(float64) != 500 || m["reasoning_effort"] != "low" {
		t.Fatalf("%s", p.Body)
	}
	if _, ok := m["max_tokens"]; ok {
		t.Fatal("the profile names the token field")
	}
	if _, ok := m["temperature"]; ok {
		t.Fatal("sampling is dropped by this profile")
	}
	if m["chat_template_kwargs"].(map[string]any)["enable_thinking"] != false {
		t.Fatal("native extras pass through untouched")
	}
	// no tokens asked: the role default fills in; streaming asks for the usage chunk
	p2, _ := Prepare("openai", []byte(`{"model":"r","stream":true,"messages":[{"role":"user","content":"x"}]}`), target("openai", Profile{}), PrepOpts{Model: "real-model", DefaultMax: 100, MaxCeil: 500})
	m2 := jm(t, p2.Body)
	if m2["max_tokens"].(float64) != 100 || !p2.Stream || m2["stream_options"].(map[string]any)["include_usage"] != true {
		t.Fatalf("%s", p2.Body)
	}
	// Anthropic native: max_tokens is clamped and the rest is untouched
	p3, _ := Prepare("anthropic", []byte(`{"model":"r","max_tokens":9999,"messages":[{"role":"user","content":"x"}],"metadata":{"user_id":"u"}}`), target("anthropic", Profile{}), PrepOpts{Model: "claude", MaxCeil: 300})
	m3 := jm(t, p3.Body)
	if m3["max_tokens"].(float64) != 300 || m3["model"] != "claude" || m3["metadata"] == nil {
		t.Fatalf("%s", p3.Body)
	}
	if _, err := Prepare("openai", []byte(`not json`), target("openai", Profile{}), PrepOpts{Model: "m"}); !errors.Is(err, ErrBadInput) {
		t.Fatalf("%v", err)
	}
}

func TestSchemaValidationRefusesExternalReferences(t *testing.T) {
	if err := ValidateJSONText(json.RawMessage(`{"$ref":"https://evil.example/schema.json"}`), `{}`); err == nil {
		t.Fatal("a schema that needs the network must not validate anything")
	}
	if err := ValidateJSONText(nil, `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	if err := ValidateJSONText(nil, `{"a":1} trailing`); err == nil {
		t.Fatal("trailing text is not a single JSON value")
	}
}
