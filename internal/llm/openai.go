package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ---- OpenAI Chat Completions: request parsing ----

// oaiDropped are request fields that carry no semantics a translation could lose.
var oaiDropped = []string{"user", "metadata", "store", "stream_options", "service_tier", "prompt_cache_key", "prompt_cache_retention", "safety_identifier"}

func oaiTexts(raw json.RawMessage, field string) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}, nil
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return nil, unsupported(field, "content must be a string or a list of text parts")
	}
	var out []string
	for j, p := range parts {
		var typ, text string
		if t, ok := p["type"]; ok {
			_ = json.Unmarshal(t, &typ)
		}
		if typ != "text" {
			return nil, unsupported(fmt.Sprintf("%s[%d].type=%s", field, j, typ), "only text parts cross protocols (no images, audio or files)")
		}
		if t, ok := p["text"]; ok {
			_ = json.Unmarshal(t, &text)
		}
		out = append(out, text)
	}
	return out, nil
}

// ParseOpenAI reads an OpenAI chat-completions request into the normalized model.
func ParseOpenAI(body []byte) (Chat, error) {
	var c Chat
	m, err := objectKeys(body)
	if err != nil {
		return c, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	for _, k := range oaiDropped {
		delete(m, k)
	}
	if raw, ok := take(m, "model"); ok {
		if err := decode(raw, &c.Model, "model"); err != nil {
			return c, err
		}
	}
	rawMsgs, ok := take(m, "messages")
	if !ok {
		return c, fmt.Errorf("%w: messages is required", ErrBadInput)
	}
	var msgs []json.RawMessage
	if err := decode(rawMsgs, &msgs, "messages"); err != nil {
		return c, err
	}
	started := false
	for i, rm := range msgs {
		mm, err := objectKeys(rm)
		if err != nil {
			return c, fmt.Errorf("%w: messages[%d] is not an object", ErrBadInput, i)
		}
		for _, k := range []string{"name", "refusal", "annotations"} {
			delete(mm, k)
		}
		var role string
		if r, ok := take(mm, "role"); ok {
			_ = json.Unmarshal(r, &role)
		}
		field := fmt.Sprintf("messages[%d].content", i)
		content, _ := take(mm, "content")
		switch role {
		case "system", "developer":
			if started {
				return c, unsupported(fmt.Sprintf("messages[%d].role=%s", i, role), "system instructions must come first")
			}
			texts, err := oaiTexts(content, field)
			if err != nil {
				return c, err
			}
			c.System = append(c.System, strings.Join(texts, ""))
		case "user":
			started = true
			texts, err := oaiTexts(content, field)
			if err != nil {
				return c, err
			}
			msg := Msg{Role: "user"}
			for _, t := range texts {
				msg.Blocks = append(msg.Blocks, Block{Type: "text", Text: t})
			}
			c.Msgs = append(c.Msgs, msg)
		case "assistant":
			started = true
			texts, err := oaiTexts(content, field)
			if err != nil {
				return c, err
			}
			msg := Msg{Role: "assistant"}
			for _, t := range texts {
				if t != "" {
					msg.Blocks = append(msg.Blocks, Block{Type: "text", Text: t})
				}
			}
			if tc, ok := take(mm, "tool_calls"); ok && !isNull(tc) {
				var calls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				}
				if err := decode(tc, &calls, fmt.Sprintf("messages[%d].tool_calls", i)); err != nil {
					return c, err
				}
				for j, call := range calls {
					if call.Type != "function" || call.ID == "" || call.Function.Name == "" {
						return c, unsupported(fmt.Sprintf("messages[%d].tool_calls[%d]", i, j), "only complete function calls cross protocols")
					}
					args := json.RawMessage(strings.TrimSpace(call.Function.Arguments))
					if len(args) == 0 {
						args = json.RawMessage("{}")
					}
					if !jsonObject(args) || !json.Valid(args) {
						return c, fmt.Errorf("%w: messages[%d].tool_calls[%d].arguments is not a JSON object", ErrBadInput, i, j)
					}
					msg.Blocks = append(msg.Blocks, Block{Type: "tool_use", ID: call.ID, Name: call.Function.Name, Input: args})
				}
			}
			if len(msg.Blocks) == 0 {
				return c, fmt.Errorf("%w: messages[%d] is an empty assistant message", ErrBadInput, i)
			}
			c.Msgs = append(c.Msgs, msg)
		case "tool":
			started = true
			var id string
			if r, ok := take(mm, "tool_call_id"); ok {
				_ = json.Unmarshal(r, &id)
			}
			if id == "" {
				return c, fmt.Errorf("%w: messages[%d] is a tool message without tool_call_id", ErrBadInput, i)
			}
			texts, err := oaiTexts(content, field)
			if err != nil {
				return c, err
			}
			blk := Block{Type: "tool_result", ToolUseID: id, Content: strings.Join(texts, "")}
			// Consecutive tool messages answer one assistant turn: keep them in one user message.
			if n := len(c.Msgs); n > 0 && c.Msgs[n-1].Role == "user" && len(c.Msgs[n-1].Blocks) > 0 && c.Msgs[n-1].Blocks[len(c.Msgs[n-1].Blocks)-1].Type == "tool_result" {
				c.Msgs[n-1].Blocks = append(c.Msgs[n-1].Blocks, blk)
			} else {
				c.Msgs = append(c.Msgs, Msg{Role: "user", Blocks: []Block{blk}})
			}
			continue
		default:
			return c, unsupported(fmt.Sprintf("messages[%d].role=%s", i, role), "")
		}
		if len(mm) > 0 {
			return c, unsupported(fmt.Sprintf("messages[%d].%s", i, firstKey(mm)), "")
		}
	}
	if len(c.Msgs) == 0 {
		return c, fmt.Errorf("%w: messages has no conversation", ErrBadInput)
	}
	for _, k := range []string{"max_completion_tokens", "max_tokens"} {
		if raw, ok := take(m, k); ok && !isNull(raw) {
			var n int
			if err := decode(raw, &n, k); err != nil {
				return c, err
			}
			if c.MaxTokens == 0 {
				c.MaxTokens = n
			}
		}
	}
	for k, dst := range map[string]**float64{"temperature": &c.Temperature, "top_p": &c.TopP} {
		if raw, ok := take(m, k); ok && !isNull(raw) {
			var f float64
			if err := decode(raw, &f, k); err != nil {
				return c, err
			}
			*dst = &f
		}
	}
	if raw, ok := take(m, "stop"); ok && !isNull(raw) {
		var one string
		if json.Unmarshal(raw, &one) == nil {
			c.Stop = []string{one}
		} else if err := decode(raw, &c.Stop, "stop"); err != nil {
			return c, err
		}
	}
	if raw, ok := take(m, "stream"); ok {
		_ = json.Unmarshal(raw, &c.Stream)
	}
	if raw, ok := take(m, "n"); ok && !isNull(raw) {
		var n int
		_ = json.Unmarshal(raw, &n)
		if n != 1 {
			return c, unsupported("n", "only one choice")
		}
	}
	for _, k := range []string{"frequency_penalty", "presence_penalty"} {
		if raw, ok := take(m, k); ok && !isNull(raw) {
			var f float64
			if json.Unmarshal(raw, &f) != nil || f != 0 {
				return c, unsupported(k, "")
			}
		}
	}
	if raw, ok := take(m, "logprobs"); ok && !isNull(raw) {
		var b bool
		if json.Unmarshal(raw, &b) != nil || b {
			return c, unsupported("logprobs", "")
		}
	}
	if raw, ok := take(m, "reasoning_effort"); ok && !isNull(raw) {
		_ = json.Unmarshal(raw, &c.ReasoningEffort)
	}
	if raw, ok := take(m, "parallel_tool_calls"); ok && !isNull(raw) {
		var b bool
		_ = json.Unmarshal(raw, &b)
		c.NoParallelTools = !b
	}
	if raw, ok := take(m, "tools"); ok && !isNull(raw) {
		var tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
				Strict      bool            `json:"strict"`
			} `json:"function"`
		}
		if err := decode(raw, &tools, "tools"); err != nil {
			return c, err
		}
		for i, t := range tools {
			if t.Type != "function" || t.Function.Name == "" {
				return c, unsupported(fmt.Sprintf("tools[%d].type=%s", i, t.Type), "only function tools cross protocols")
			}
			schema := t.Function.Parameters
			if isNull(schema) {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			c.Tools = append(c.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: schema, Strict: t.Function.Strict})
		}
	}
	if raw, ok := take(m, "tool_choice"); ok && !isNull(raw) {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			switch s {
			case "auto":
				c.ToolChoice = &ToolChoice{Mode: "auto"}
			case "none":
				c.ToolChoice = &ToolChoice{Mode: "none"}
			case "required":
				c.ToolChoice = &ToolChoice{Mode: "any"}
			default:
				return c, unsupported("tool_choice", s)
			}
		} else {
			var o struct {
				Type     string `json:"type"`
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			}
			if json.Unmarshal(raw, &o) != nil || o.Type != "function" || o.Function.Name == "" {
				return c, unsupported("tool_choice", "only auto, none, required or a named function")
			}
			c.ToolChoice = &ToolChoice{Mode: "tool", Name: o.Function.Name}
		}
	}
	if raw, ok := take(m, "response_format"); ok && !isNull(raw) {
		var rf struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
				Strict bool            `json:"strict"`
			} `json:"json_schema"`
		}
		if err := decode(raw, &rf, "response_format"); err != nil {
			return c, err
		}
		switch rf.Type {
		case "text", "":
		case "json_object":
			c.Format = &Format{Kind: "json_object"}
		case "json_schema":
			if !jsonObject(rf.JSONSchema.Schema) {
				return c, fmt.Errorf("%w: response_format.json_schema.schema is required", ErrBadInput)
			}
			c.Format = &Format{Kind: "json_schema", Name: rf.JSONSchema.Name, Schema: rf.JSONSchema.Schema, Strict: rf.JSONSchema.Strict}
		default:
			return c, unsupported("response_format.type="+rf.Type, "")
		}
	}
	if len(m) > 0 {
		return c, unsupported(firstKey(m), "")
	}
	return c, nil
}

// ---- OpenAI Chat Completions: request emission ----

func oaiContent(texts []string) any {
	if len(texts) == 1 {
		return texts[0]
	}
	parts := make([]map[string]string, 0, len(texts))
	for _, t := range texts {
		parts = append(parts, map[string]string{"type": "text", "text": t})
	}
	return parts
}

// ToOpenAI writes the normalized request as an OpenAI chat-completions body (token fields are adapted per target later).
func (c Chat) ToOpenAI() ([]byte, error) {
	var msgs []any
	for _, s := range c.System {
		msgs = append(msgs, map[string]any{"role": "system", "content": s})
	}
	for i, m := range c.Msgs {
		switch m.Role {
		case "user":
			var texts []string
			seenText := false
			for _, b := range m.Blocks {
				switch b.Type {
				case "tool_result":
					if seenText {
						return nil, unsupported(fmt.Sprintf("messages[%d]", i), "tool results must come first in a user message")
					}
					msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": b.ToolUseID, "content": b.Content})
				case "text":
					seenText = true
					texts = append(texts, b.Text)
				default:
					return nil, unsupported(fmt.Sprintf("messages[%d] block %s", i, b.Type), "")
				}
			}
			if len(texts) > 0 {
				msgs = append(msgs, map[string]any{"role": "user", "content": oaiContent(texts)})
			}
		case "assistant":
			out := map[string]any{"role": "assistant"}
			var texts []string
			var calls []any
			for _, b := range m.Blocks {
				switch b.Type {
				case "text":
					texts = append(texts, b.Text)
				case "tool_use":
					calls = append(calls, map[string]any{"id": b.ID, "type": "function", "function": map[string]any{"name": b.Name, "arguments": string(b.Input)}})
				default:
					return nil, unsupported(fmt.Sprintf("messages[%d] block %s", i, b.Type), "")
				}
			}
			if len(texts) > 0 {
				out["content"] = oaiContent(texts)
			} else {
				out["content"] = nil
			}
			if len(calls) > 0 {
				out["tool_calls"] = calls
			}
			msgs = append(msgs, out)
		}
	}
	req := map[string]any{"model": c.Model, "messages": msgs}
	if len(c.Tools) > 0 {
		var tools []any
		for _, t := range c.Tools {
			fn := map[string]any{"name": t.Name, "parameters": json.RawMessage(t.Schema)}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			if t.Strict {
				fn["strict"] = true
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		req["tools"] = tools
	}
	if tc := c.ToolChoice; tc != nil {
		switch tc.Mode {
		case "auto", "none":
			req["tool_choice"] = tc.Mode
		case "any":
			req["tool_choice"] = "required"
		case "tool":
			req["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": tc.Name}}
		}
	}
	if c.NoParallelTools {
		req["parallel_tool_calls"] = false
	}
	if c.MaxTokens > 0 {
		req["max_tokens"] = c.MaxTokens
	}
	if c.Temperature != nil {
		req["temperature"] = *c.Temperature
	}
	if c.TopP != nil {
		req["top_p"] = *c.TopP
	}
	if len(c.Stop) > 0 {
		req["stop"] = c.Stop
	}
	if c.Stream {
		req["stream"] = true
	}
	if c.ReasoningEffort != "" {
		req["reasoning_effort"] = c.ReasoningEffort
	}
	if f := c.Format; f != nil {
		switch f.Kind {
		case "json_object":
			req["response_format"] = map[string]any{"type": "json_object"}
		case "json_schema":
			name := f.Name
			if name == "" {
				name = "response"
			}
			js := map[string]any{"name": name, "schema": json.RawMessage(f.Schema)}
			if f.Strict {
				js["strict"] = true
			}
			req["response_format"] = map[string]any{"type": "json_schema", "json_schema": js}
		}
	}
	return json.Marshal(req)
}

// ---- OpenAI Chat Completions: response ----

func oaiStopToNormal(s string) (string, error) {
	switch s {
	case "stop", "":
		return "stop", nil
	case "length":
		return "length", nil
	case "tool_calls", "function_call":
		return "tool_calls", nil
	case "content_filter":
		return "content_filter", nil
	}
	return "", unsupported("finish_reason="+s, "")
}

// ParseOpenAIReply reads a non-streaming OpenAI response.
func ParseOpenAIReply(body []byte) (Reply, error) {
	var r Reply
	var in struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content   json.RawMessage `json:"content"`
				Refusal   string          `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     *int `json:"prompt_tokens"`
			CompletionTokens *int `json:"completion_tokens"`
			PromptDetails    struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails struct {
				Reasoning int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return r, fmt.Errorf("provider answer is not an OpenAI chat completion")
	}
	if len(in.Choices) != 1 {
		return r, fmt.Errorf("provider answer has %d choices, want 1", len(in.Choices))
	}
	ch := in.Choices[0]
	r.ID, r.Model = in.ID, in.Model
	texts, err := oaiTexts(ch.Message.Content, "message.content")
	if err != nil {
		return r, err
	}
	if t := strings.Join(texts, ""); t != "" {
		r.Blocks = append(r.Blocks, Block{Type: "text", Text: t})
	}
	if ch.Message.Refusal != "" && len(r.Blocks) == 0 {
		r.Blocks = append(r.Blocks, Block{Type: "text", Text: ch.Message.Refusal})
	}
	for _, call := range ch.Message.ToolCalls {
		args := json.RawMessage(strings.TrimSpace(call.Function.Arguments))
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		if call.Type != "function" || !json.Valid(args) || !jsonObject(args) {
			return r, fmt.Errorf("provider returned a malformed tool call")
		}
		r.Blocks = append(r.Blocks, Block{Type: "tool_use", ID: call.ID, Name: call.Function.Name, Input: args})
	}
	if r.Stop, err = oaiStopToNormal(ch.FinishReason); err != nil {
		return r, err
	}
	if u := in.Usage; u != nil && u.PromptTokens != nil && u.CompletionTokens != nil {
		r.Usage = Usage{Known: true, Prompt: *u.PromptTokens, Completion: *u.CompletionTokens, CacheRead: u.PromptDetails.Cached, Reasoning: u.CompletionDetails.Reasoning}
	}
	return r, nil
}

// ToOpenAI writes the reply as an OpenAI chat completion; model is what the caller asked for.
func (r Reply) ToOpenAI(model string, now time.Time) ([]byte, error) {
	msg := map[string]any{"role": "assistant"}
	var calls []any
	for _, b := range r.Blocks {
		if b.Type == "tool_use" {
			calls = append(calls, map[string]any{"id": b.ID, "type": "function", "function": map[string]any{"name": b.Name, "arguments": string(b.Input)}})
		}
	}
	if t := r.Text(); t != "" || len(calls) == 0 {
		msg["content"] = t
	} else {
		msg["content"] = nil
	}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	id := r.ID
	if id == "" {
		id = "chatcmpl-cammut"
	}
	out := map[string]any{"id": id, "object": "chat.completion", "created": now.Unix(), "model": model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": r.Stop}}}
	if r.Usage.Known {
		u := map[string]any{"prompt_tokens": r.Usage.Prompt, "completion_tokens": r.Usage.Completion, "total_tokens": r.Usage.Prompt + r.Usage.Completion}
		if r.Usage.CacheRead > 0 {
			u["prompt_tokens_details"] = map[string]any{"cached_tokens": r.Usage.CacheRead}
		}
		out["usage"] = u
	}
	return json.Marshal(out)
}

// ErrorToOpenAI renders an error in the OpenAI shape.
func ErrorToOpenAI(status int, msg, code string) []byte {
	typ := "invalid_request_error"
	if status >= 500 {
		typ = "server_error"
	} else if status == 429 {
		typ = "rate_limit_error"
	} else if status == 401 || status == 403 {
		typ = "authentication_error"
	}
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": typ, "code": code}})
	return b
}
