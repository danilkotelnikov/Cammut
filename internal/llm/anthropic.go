package llm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// ---- Anthropic Messages: request parsing ----

var anthDropped = []string{"metadata", "service_tier"}

// anthText reads a string or a list of text blocks. cache_control only affects caching and is dropped.
func anthText(raw json.RawMessage, field string) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}, nil
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return nil, unsupported(field, "must be a string or a list of text blocks")
	}
	var out []string
	for j, b := range blocks {
		var typ, text string
		_ = json.Unmarshal(b["type"], &typ)
		if typ != "text" {
			return nil, unsupported(fmt.Sprintf("%s[%d].type=%s", field, j, typ), "only text blocks cross protocols")
		}
		if _, ok := b["citations"]; ok && !isNull(b["citations"]) {
			return nil, unsupported(fmt.Sprintf("%s[%d].citations", field, j), "")
		}
		_ = json.Unmarshal(b["text"], &text)
		out = append(out, text)
	}
	return out, nil
}

// ParseAnthropic reads an Anthropic Messages request into the normalized model.
func ParseAnthropic(body []byte) (Chat, error) {
	var c Chat
	m, err := objectKeys(body)
	if err != nil {
		return c, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	for _, k := range anthDropped {
		delete(m, k)
	}
	if raw, ok := take(m, "model"); ok {
		if err := decode(raw, &c.Model, "model"); err != nil {
			return c, err
		}
	}
	if raw, ok := take(m, "max_tokens"); ok && !isNull(raw) {
		if err := decode(raw, &c.MaxTokens, "max_tokens"); err != nil {
			return c, err
		}
	}
	if raw, ok := take(m, "system"); ok {
		texts, err := anthText(raw, "system")
		if err != nil {
			return c, err
		}
		c.System = texts
	}
	rawMsgs, ok := take(m, "messages")
	if !ok {
		return c, fmt.Errorf("%w: messages is required", ErrBadInput)
	}
	var msgs []json.RawMessage
	if err := decode(rawMsgs, &msgs, "messages"); err != nil {
		return c, err
	}
	for i, rm := range msgs {
		mm, err := objectKeys(rm)
		if err != nil {
			return c, fmt.Errorf("%w: messages[%d] is not an object", ErrBadInput, i)
		}
		var role string
		_ = json.Unmarshal(mm["role"], &role)
		if role != "user" && role != "assistant" {
			return c, unsupported(fmt.Sprintf("messages[%d].role=%s", i, role), "")
		}
		msg := Msg{Role: role}
		content := mm["content"]
		var s string
		if json.Unmarshal(content, &s) == nil {
			msg.Blocks = append(msg.Blocks, Block{Type: "text", Text: s})
		} else {
			var blocks []map[string]json.RawMessage
			if err := decode(content, &blocks, fmt.Sprintf("messages[%d].content", i)); err != nil {
				return c, err
			}
			sawNonResult := false
			for j, b := range blocks {
				var typ string
				_ = json.Unmarshal(b["type"], &typ)
				field := fmt.Sprintf("messages[%d].content[%d]", i, j)
				switch typ {
				case "text":
					if _, ok := b["citations"]; ok && !isNull(b["citations"]) {
						return c, unsupported(field+".citations", "")
					}
					var t string
					_ = json.Unmarshal(b["text"], &t)
					msg.Blocks = append(msg.Blocks, Block{Type: "text", Text: t})
					sawNonResult = true
				case "tool_use":
					if role != "assistant" {
						return c, unsupported(field+".type=tool_use", "tool calls belong to the assistant")
					}
					blk := Block{Type: "tool_use", Input: b["input"]}
					_ = json.Unmarshal(b["id"], &blk.ID)
					_ = json.Unmarshal(b["name"], &blk.Name)
					if blk.ID == "" || blk.Name == "" {
						return c, fmt.Errorf("%w: %s needs id and name", ErrBadInput, field)
					}
					if isNull(blk.Input) {
						blk.Input = json.RawMessage("{}")
					}
					if !jsonObject(blk.Input) {
						return c, fmt.Errorf("%w: %s.input is not an object", ErrBadInput, field)
					}
					msg.Blocks = append(msg.Blocks, blk)
				case "tool_result":
					if role != "user" {
						return c, unsupported(field+".type=tool_result", "tool results belong to the user turn")
					}
					if sawNonResult {
						return c, unsupported(field, "tool results must come first in a user message")
					}
					blk := Block{Type: "tool_result"}
					_ = json.Unmarshal(b["tool_use_id"], &blk.ToolUseID)
					_ = json.Unmarshal(b["is_error"], &blk.IsError)
					texts, err := anthText(b["content"], field+".content")
					if err != nil {
						return c, err
					}
					blk.Content = strings.Join(texts, "")
					if blk.ToolUseID == "" {
						return c, fmt.Errorf("%w: %s needs tool_use_id", ErrBadInput, field)
					}
					msg.Blocks = append(msg.Blocks, blk)
				default:
					return c, unsupported(field+".type="+typ, "images, documents, thinking and server tools do not cross protocols")
				}
			}
		}
		c.Msgs = append(c.Msgs, msg)
	}
	if len(c.Msgs) == 0 {
		return c, fmt.Errorf("%w: messages has no conversation", ErrBadInput)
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
	if raw, ok := take(m, "stop_sequences"); ok && !isNull(raw) {
		if err := decode(raw, &c.Stop, "stop_sequences"); err != nil {
			return c, err
		}
	}
	if raw, ok := take(m, "stream"); ok {
		_ = json.Unmarshal(raw, &c.Stream)
	}
	if raw, ok := take(m, "thinking"); ok && !isNull(raw) {
		var th struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &th)
		if th.Type != "disabled" {
			return c, unsupported("thinking", "extended thinking and its signed blocks do not cross protocols")
		}
	}
	if raw, ok := take(m, "tools"); ok && !isNull(raw) {
		var tools []map[string]json.RawMessage
		if err := decode(raw, &tools, "tools"); err != nil {
			return c, err
		}
		for i, t := range tools {
			var typ string
			_ = json.Unmarshal(t["type"], &typ)
			if typ != "" && typ != "custom" {
				return c, unsupported(fmt.Sprintf("tools[%d].type=%s", i, typ), "server tools do not cross protocols")
			}
			tl := Tool{}
			_ = json.Unmarshal(t["name"], &tl.Name)
			_ = json.Unmarshal(t["description"], &tl.Description)
			_ = json.Unmarshal(t["strict"], &tl.Strict)
			tl.Schema = t["input_schema"]
			if tl.Name == "" || !jsonObject(tl.Schema) {
				return c, fmt.Errorf("%w: tools[%d] needs name and input_schema", ErrBadInput, i)
			}
			c.Tools = append(c.Tools, tl)
		}
	}
	if raw, ok := take(m, "tool_choice"); ok && !isNull(raw) {
		var tc struct {
			Type     string `json:"type"`
			Name     string `json:"name"`
			NoParall bool   `json:"disable_parallel_tool_use"`
		}
		if err := decode(raw, &tc, "tool_choice"); err != nil {
			return c, err
		}
		switch tc.Type {
		case "auto", "none", "any":
			c.ToolChoice = &ToolChoice{Mode: tc.Type}
		case "tool":
			if tc.Name == "" {
				return c, fmt.Errorf("%w: tool_choice.name is required", ErrBadInput)
			}
			c.ToolChoice = &ToolChoice{Mode: "tool", Name: tc.Name}
		default:
			return c, unsupported("tool_choice.type="+tc.Type, "")
		}
		c.NoParallelTools = tc.NoParall
	}
	if raw, ok := take(m, "output_config"); ok && !isNull(raw) {
		var oc map[string]json.RawMessage
		if err := decode(raw, &oc, "output_config"); err != nil {
			return c, err
		}
		if f, ok := oc["format"]; ok && !isNull(f) {
			var af struct {
				Type   string          `json:"type"`
				Schema json.RawMessage `json:"schema"`
			}
			if err := decode(f, &af, "output_config.format"); err != nil {
				return c, err
			}
			if af.Type != "json_schema" || !jsonObject(af.Schema) {
				return c, unsupported("output_config.format", "only json_schema")
			}
			c.Format = &Format{Kind: "json_schema", Schema: af.Schema, Strict: true}
		}
		delete(oc, "format")
		if len(oc) > 0 {
			return c, unsupported("output_config."+firstKey(oc), "")
		}
	}
	if len(m) > 0 {
		return c, unsupported(firstKey(m), "")
	}
	return c, nil
}

// ---- Anthropic Messages: request emission ----

var anthIDBad = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// anthID makes a tool-call id acceptable to Anthropic (^[a-zA-Z0-9_-]+$), consistently for use and result.
func anthID(id string) string { return anthIDBad.ReplaceAllString(id, "_") }

// BestEffortJSONSentence is what a json_object request becomes on a target without native JSON mode.
const BestEffortJSONSentence = "Respond with exactly one JSON object and nothing else."

// ToAnthropic writes the normalized request as an Anthropic Messages body. defaultMax fills the required max_tokens.
// A json_object request has no native equivalent: it becomes the BestEffortJSONSentence, and the returned flag tells
// the caller to validate the answer and label it best-effort.
func (c Chat) ToAnthropic(defaultMax int) (body []byte, bestEffortJSON bool, err error) {
	if c.ReasoningEffort != "" {
		return nil, false, unsupported("reasoning_effort", "no verified Anthropic equivalent")
	}
	req := map[string]any{"model": c.Model}
	max := c.MaxTokens
	if max <= 0 {
		max = defaultMax
	}
	req["max_tokens"] = max
	system := append([]string{}, c.System...)
	if c.Format != nil && c.Format.Kind == "json_object" {
		system = append(system, BestEffortJSONSentence)
		bestEffortJSON = true
	}
	switch len(system) {
	case 0:
	case 1:
		req["system"] = system[0]
	default:
		var blocks []map[string]string
		for _, s := range system {
			blocks = append(blocks, map[string]string{"type": "text", "text": s})
		}
		req["system"] = blocks
	}
	var msgs []any
	for i, m := range c.Msgs {
		var blocks []any
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				if b.Text == "" {
					continue // Anthropic rejects empty text blocks
				}
				blocks = append(blocks, map[string]any{"type": "text", "text": b.Text})
			case "tool_use":
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": anthID(b.ID), "name": b.Name, "input": json.RawMessage(b.Input)})
			case "tool_result":
				blk := map[string]any{"type": "tool_result", "tool_use_id": anthID(b.ToolUseID), "content": b.Content}
				if b.IsError {
					blk["is_error"] = true
				}
				blocks = append(blocks, blk)
			default:
				return nil, false, unsupported(fmt.Sprintf("messages[%d] block %s", i, b.Type), "")
			}
		}
		if len(blocks) == 0 {
			return nil, false, fmt.Errorf("%w: messages[%d] has no content", ErrBadInput, i)
		}
		msgs = append(msgs, map[string]any{"role": m.Role, "content": blocks})
	}
	req["messages"] = msgs
	if len(c.Tools) > 0 {
		var tools []any
		for _, t := range c.Tools {
			tl := map[string]any{"name": t.Name, "input_schema": json.RawMessage(t.Schema)}
			if t.Description != "" {
				tl["description"] = t.Description
			}
			tools = append(tools, tl)
		}
		req["tools"] = tools
	}
	if tc := c.ToolChoice; tc != nil {
		o := map[string]any{"type": tc.Mode}
		if tc.Mode == "tool" {
			o["name"] = tc.Name
		}
		if c.NoParallelTools && tc.Mode != "none" {
			o["disable_parallel_tool_use"] = true
		}
		req["tool_choice"] = o
	} else if c.NoParallelTools && len(c.Tools) > 0 {
		req["tool_choice"] = map[string]any{"type": "auto", "disable_parallel_tool_use": true}
	}
	if c.Temperature != nil {
		req["temperature"] = *c.Temperature
	}
	if c.TopP != nil {
		req["top_p"] = *c.TopP
	}
	if len(c.Stop) > 0 {
		req["stop_sequences"] = c.Stop
	}
	if c.Stream {
		req["stream"] = true
	}
	if f := c.Format; f != nil && f.Kind == "json_schema" {
		req["output_config"] = map[string]any{"format": map[string]any{"type": "json_schema", "schema": json.RawMessage(f.Schema)}}
	}
	body, err = json.Marshal(req)
	return body, bestEffortJSON, err
}

// ---- Anthropic Messages: response ----

func anthStopToNormal(s string) (string, error) {
	switch s {
	case "end_turn", "stop_sequence", "":
		return "stop", nil
	case "max_tokens", "model_context_window_exceeded":
		return "length", nil
	case "tool_use":
		return "tool_calls", nil
	case "refusal":
		return "content_filter", nil
	}
	return "", unsupported("stop_reason="+s, "")
}

// ParseAnthropicReply reads a non-streaming Anthropic response.
func ParseAnthropicReply(body []byte) (Reply, error) {
	var r Reply
	var in struct {
		ID         string                       `json:"id"`
		Model      string                       `json:"model"`
		Content    []map[string]json.RawMessage `json:"content"`
		StopReason string                       `json:"stop_reason"`
		Usage      *struct {
			In    *int `json:"input_tokens"`
			Out   *int `json:"output_tokens"`
			CRead int  `json:"cache_read_input_tokens"`
			CNew  int  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.Content == nil && in.StopReason == "" {
		return r, fmt.Errorf("provider answer is not an Anthropic message")
	}
	r.ID, r.Model = in.ID, in.Model
	for _, b := range in.Content {
		var typ string
		_ = json.Unmarshal(b["type"], &typ)
		switch typ {
		case "text":
			var t string
			_ = json.Unmarshal(b["text"], &t)
			r.Blocks = append(r.Blocks, Block{Type: "text", Text: t})
		case "tool_use":
			blk := Block{Type: "tool_use", Input: b["input"]}
			_ = json.Unmarshal(b["id"], &blk.ID)
			_ = json.Unmarshal(b["name"], &blk.Name)
			if isNull(blk.Input) {
				blk.Input = json.RawMessage("{}")
			}
			r.Blocks = append(r.Blocks, blk)
		default:
			return r, unsupported("content block "+typ, "thinking and server-tool blocks do not cross protocols")
		}
	}
	var err error
	if r.Stop, err = anthStopToNormal(in.StopReason); err != nil {
		return r, err
	}
	if u := in.Usage; u != nil && u.In != nil && u.Out != nil {
		r.Usage = Usage{Known: true, Prompt: *u.In + u.CRead + u.CNew, Completion: *u.Out, CacheRead: u.CRead, CacheWrite: u.CNew}
	}
	return r, nil
}

// ToAnthropic writes the reply as an Anthropic message; model is what the caller asked for.
func (r Reply) ToAnthropic(model string) ([]byte, error) {
	content := []any{}
	for _, b := range r.Blocks {
		switch b.Type {
		case "text":
			content = append(content, map[string]any{"type": "text", "text": b.Text})
		case "tool_use":
			content = append(content, map[string]any{"type": "tool_use", "id": anthID(b.ID), "name": b.Name, "input": json.RawMessage(b.Input)})
		}
	}
	stop := map[string]string{"stop": "end_turn", "length": "max_tokens", "tool_calls": "tool_use", "content_filter": "refusal"}[r.Stop]
	if stop == "" {
		return nil, unsupported("finish_reason="+r.Stop, "")
	}
	id := r.ID
	if id == "" || !strings.HasPrefix(id, "msg_") {
		id = "msg_" + anthID(strings.TrimPrefix(id, "chatcmpl-"))
	}
	in := r.Usage.Prompt - r.Usage.CacheRead - r.Usage.CacheWrite
	if in < 0 {
		in = 0
	}
	usage := map[string]any{"input_tokens": in, "output_tokens": r.Usage.Completion}
	if r.Usage.CacheRead > 0 {
		usage["cache_read_input_tokens"] = r.Usage.CacheRead
	}
	return json.Marshal(map[string]any{"id": id, "type": "message", "role": "assistant", "model": model, "content": content,
		"stop_reason": stop, "stop_sequence": nil, "usage": usage})
}

// ErrorToAnthropic renders an error in the Anthropic shape.
func ErrorToAnthropic(status int, msg, typ string) []byte {
	if typ == "" {
		typ = "invalid_request_error"
		switch {
		case status == 401:
			typ = "authentication_error"
		case status == 403:
			typ = "permission_error"
		case status == 404:
			typ = "not_found_error"
		case status == 429:
			typ = "rate_limit_error"
		case status >= 500:
			typ = "api_error"
		}
	}
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}})
	return b
}
