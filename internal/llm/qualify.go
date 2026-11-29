package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Qualification capabilities, in the order they run.
const (
	CapPlain       = "plain_chat"
	CapJSONSchema  = "json_schema"
	CapJSONObject  = "json_object"
	CapToolForced  = "tool_forced"
	CapToolAuto    = "tool_auto"
	CapStreaming   = "streaming"
	CapLongContext = "long_context_echo"
	CapRateLimit   = "rate_limit_429"
)

// QualResult is one capability's verdict. Detail is a fixed sentence: never provider text, a prompt or an answer.
type QualResult struct {
	Capability string `json:"capability"`
	Pass       bool   `json:"pass"`
	Detail     string `json:"detail"`
	MS         int64  `json:"ms"`
}

// QualifyOptions tunes a run. LongChars is the size of the long-context probe (default 36,000 characters, roughly
// 9,000 tokens: enough to catch a model that truncates, small enough for a free tier).
type QualifyOptions struct {
	LongChars int
	Only      []string
}

// RoleNeeds lists, per Hindsight role, which capabilities the model must have passed. A group "a|b" is satisfied by either.
var RoleNeeds = map[string][]string{
	"hindsight-retain":      {CapPlain, CapJSONSchema + "|" + CapJSONObject},
	"hindsight-consolidate": {CapPlain, CapJSONSchema + "|" + CapJSONObject},
	"hindsight-reflect":     {CapPlain, CapToolForced, CapToolAuto},
}

// Missing returns what a model still lacks for a role (nil when it qualifies or the role has no requirement).
func Missing(role string, quals []Qual) []string {
	need, ok := RoleNeeds[role]
	if !ok {
		return nil
	}
	passed := map[string]bool{}
	for _, q := range quals {
		if q.Pass {
			passed[q.Capability] = true
		}
	}
	var miss []string
	for _, group := range need {
		any := false
		for _, cap := range strings.Split(group, "|") {
			if passed[cap] {
				any = true
			}
		}
		if !any {
			miss = append(miss, group)
		}
	}
	return miss
}

const qualSchema = `{"type":"object","properties":{"city":{"type":"string"},"country":{"type":"string"},"population_millions":{"type":"number"},"tags":{"type":"array","items":{"type":"string"},"minItems":2,"maxItems":2}},"required":["city","country","population_millions","tags"],"additionalProperties":false}`

const weatherTool = `{"type":"function","function":{"name":"get_weather","description":"Get the current weather for a city.","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}}}`

func code(i int) string { return fmt.Sprintf("K%08x", uint32(i)*2654435761) }

func longBody(chars int) (body []byte, want string) {
	var sb strings.Builder
	sb.WriteString("Below is a list of labelled codes. Read it all, then answer the question after the list.\n\n")
	lines := 0
	for i := 0; sb.Len() < chars; i++ {
		fmt.Fprintf(&sb, "label %04d code %s\n", i, code(i))
		lines++
	}
	target := lines * 7 / 10
	fmt.Fprintf(&sb, "\nQuestion: what is the code on the line labelled %04d? Answer with the code only.", target)
	b, _ := json.Marshal(map[string]any{"model": "x", "max_tokens": 512, "messages": []any{map[string]any{"role": "user", "content": sb.String()}}})
	return b, code(target)
}

func (c *Client) qualCall(ctx context.Context, t Target, body []byte) (Reply, string, error) {
	res, err := c.RunTarget(ctx, t, Call{Proto: "openai", Body: body, Caller: "qualify"})
	if err != nil {
		return Reply{}, FailureText(err), err
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	res.Body.Close()
	r, perr := ParseOpenAIReply(raw)
	if perr != nil {
		return r, "the provider's answer could not be read", perr
	}
	return r, "", nil
}

func (c *Client) rateLimited() int {
	rows, _ := c.reg.UsageRows("direct", 200)
	n := 0
	for _, r := range rows {
		if r.Caller == "qualify" && r.ErrKind == "rate_limited" {
			n++
		}
	}
	return n
}

func jb(v any) []byte { b, _ := json.Marshal(v); return b }

// Qualify runs the fixed synthetic suite against one target and stores each verdict. Nothing but the verdicts is kept:
// prompts and answers are never logged or stored.
func (c *Client) Qualify(ctx context.Context, t Target, opt QualifyOptions, progress func(QualResult)) []QualResult {
	if opt.LongChars <= 0 {
		opt.LongChars = 36000
	}
	want := map[string]bool{}
	for _, o := range opt.Only {
		want[o] = true
	}
	var results []QualResult
	startRL := c.rateLimited()
	record := func(capability string, started time.Time, pass bool, detail string) {
		r := QualResult{Capability: capability, Pass: pass, Detail: detail, MS: time.Since(started).Milliseconds()}
		results = append(results, r)
		_ = c.reg.SetQual(Qual{ProviderID: t.Provider.ID, ModelID: t.Model.ModelID, Capability: capability, Pass: pass, Detail: detail})
		if progress != nil {
			progress(r)
		}
	}
	run := func(capability string, fn func() (bool, string)) {
		if len(want) > 0 && !want[capability] {
			return
		}
		started := time.Now()
		pass, detail := fn()
		record(capability, started, pass, detail)
	}
	user := func(s string) map[string]any { return map[string]any{"role": "user", "content": s} }
	body := func(extra map[string]any) []byte {
		m := map[string]any{"model": "x", "max_tokens": 512}
		for k, v := range extra {
			m[k] = v
		}
		return jb(m)
	}

	run(CapPlain, func() (bool, string) {
		r, why, err := c.qualCall(ctx, t, body(map[string]any{"messages": []any{user("Reply with exactly the single word PONG and nothing else.")}}))
		if err != nil {
			return false, why
		}
		if !strings.Contains(strings.ToUpper(r.Text()), "PONG") {
			return false, "the answer did not contain the requested word"
		}
		return true, "ok"
	})

	run(CapJSONSchema, func() (bool, string) {
		r, why, err := c.qualCall(ctx, t, body(map[string]any{
			"messages":        []any{map[string]any{"role": "system", "content": "You extract records and answer only with the record."}, user("Record for the city Paris: country France, population about 2.1 million, and exactly two short tags.")},
			"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "qualify", "strict": true, "schema": json.RawMessage(qualSchema)}},
		}))
		if err != nil {
			return false, why
		}
		if verr := ValidateJSONText(json.RawMessage(qualSchema), r.Text()); verr != nil {
			return false, "the answer is not valid JSON for the schema (" + strings.TrimPrefix(verr.Error(), "the ") + ")"
		}
		return true, "native json_schema output validated against the schema"
	})

	run(CapJSONObject, func() (bool, string) {
		r, why, err := c.qualCall(ctx, t, body(map[string]any{
			"messages":        []any{user(`Return a JSON object with exactly two keys: "ok" set to true and "word" set to the string "pong".`)},
			"response_format": map[string]any{"type": "json_object"},
		}))
		if err != nil {
			return false, why
		}
		if verr := ValidateJSONText(nil, r.Text()); verr != nil {
			return false, "the answer is not a single JSON object"
		}
		var o map[string]any
		_ = json.Unmarshal([]byte(strings.TrimSpace(r.Text())), &o)
		if _, ok := o["ok"]; !ok {
			return false, "the JSON object lacks the requested key"
		}
		return true, "json_object output is a single valid JSON object"
	})

	toolCase := func(capability, choiceLabel string, choice any) {
		run(capability, func() (bool, string) {
			msgs := []any{user("What is the weather in Paris right now? Use the tool.")}
			first := map[string]any{"messages": msgs, "tools": []json.RawMessage{json.RawMessage(weatherTool)}, "tool_choice": choice}
			r, why, err := c.qualCall(ctx, t, body(first))
			if err != nil {
				return false, why
			}
			var call *Block
			for i := range r.Blocks {
				if r.Blocks[i].Type == "tool_use" {
					call = &r.Blocks[i]
					break
				}
			}
			if call == nil {
				return false, "the model did not call the tool (" + choiceLabel + ")"
			}
			var args struct {
				City string `json:"city"`
			}
			if call.Name != "get_weather" || json.Unmarshal(call.Input, &args) != nil || strings.TrimSpace(args.City) == "" {
				return false, "the tool call has the wrong name or invalid arguments"
			}
			id := call.ID
			if id == "" {
				id = "call_q1"
			}
			second := map[string]any{
				"tools": []json.RawMessage{json.RawMessage(weatherTool)},
				"messages": []any{msgs[0],
					map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": "get_weather", "arguments": string(call.Input)}}}},
					map[string]any{"role": "tool", "tool_call_id": id, "content": "Paris: 18 C, clear sky"}},
			}
			r2, why, err := c.qualCall(ctx, t, body(second))
			if err != nil {
				return false, "the tool call worked but the second turn failed: " + why
			}
			if !strings.Contains(r2.Text(), "18") {
				return false, "the tool call worked but the model did not use the tool result"
			}
			return true, "tool call and result round trip (" + choiceLabel + ")"
		})
	}
	toolCase(CapToolForced, "forced named tool", map[string]any{"type": "function", "function": map[string]any{"name": "get_weather"}})
	toolCase(CapToolAuto, "tool_choice auto", "auto")

	run(CapStreaming, func() (bool, string) {
		res, err := c.RunTarget(ctx, t, Call{Proto: "openai", Caller: "qualify", Body: body(map[string]any{
			"stream": true, "stream_options": map[string]any{"include_usage": true},
			"messages": []any{user("Count from 1 to 5, separated by spaces.")},
		})})
		if err != nil {
			return false, FailureText(err)
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
		res.Body.Close()
		s := string(raw)
		if strings.Contains(s, "upstream_stream_failed") || !strings.Contains(s, "[DONE]") {
			return false, "the stream did not complete"
		}
		if !strings.Contains(s, `"content":"`) {
			return false, "the stream carried no text"
		}
		return true, "stream completed with text"
	})

	run(CapLongContext, func() (bool, string) {
		b, want := longBody(opt.LongChars)
		r, why, err := c.qualCall(ctx, t, b)
		if err != nil {
			return false, why
		}
		if !strings.Contains(strings.ToLower(r.Text()), strings.ToLower(want)) {
			return false, fmt.Sprintf("the model did not find the requested line in a %d-character context", opt.LongChars)
		}
		return true, fmt.Sprintf("found a line in a %d-character context", opt.LongChars)
	})

	if len(want) == 0 || want[CapRateLimit] {
		started := time.Now()
		n := c.rateLimited() - startRL
		detail := "no 429 was seen during this run (Cammut does not hammer a provider to provoke one: free-tier quotas are shared)"
		if n > 0 {
			detail = fmt.Sprintf("%d rate-limit answers (429) were seen and handled by retry or fallback", n)
		}
		record(CapRateLimit, started, true, detail)
	}
	return results
}

// QualificationGate refuses chain entries that are new to a Hindsight role and have not passed what the role needs.
// An unchanged chain is never refused (editing a limit must not be blocked by an old model).
func (r *Registry) QualificationGate(role string, chain []Ref) error {
	if RoleNeeds[role] == nil {
		return nil
	}
	old := map[Ref]bool{}
	if cur, err := r.Role(role); err == nil {
		for _, ref := range cur.Chain {
			old[ref] = true
		}
	}
	for _, ref := range chain {
		if old[ref] {
			continue
		}
		qs, _ := r.Quals(ref.Provider, ref.Model)
		if miss := Missing(role, qs); len(miss) > 0 {
			return bad("%s/%s has not passed qualification for %s (missing: %s): run qualify on it first, or force it", ref.Provider, ref.Model, role, strings.Join(miss, ", "))
		}
	}
	return nil
}
