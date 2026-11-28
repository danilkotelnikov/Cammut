package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// The two wire protocols are translated through one small normalized model of a chat exchange. A parser accepts a
// deliberately narrow subset of its protocol and refuses (ErrUnsupported) everything else, so nothing is dropped
// silently; an emitter writes the subset in the other protocol.

// ErrUnsupported names the field a cross-protocol translation cannot carry.
type ErrUnsupported struct{ Field, Why string }

func (e ErrUnsupported) Error() string {
	if e.Why == "" {
		return "unsupported across protocols: " + e.Field
	}
	return "unsupported across protocols: " + e.Field + " (" + e.Why + ")"
}

func unsupported(field, why string) error { return ErrUnsupported{Field: field, Why: why} }

// Block is one piece of message content: text, a tool call or a tool result.
type Block struct {
	Type      string // text | tool_use | tool_result
	Text      string
	ID, Name  string          // tool_use
	Input     json.RawMessage // tool_use arguments, a JSON object
	ToolUseID string          // tool_result
	Content   string          // tool_result text
	IsError   bool
}

// Msg has role user or assistant. A tool result is a block of a user message.
type Msg struct {
	Role   string
	Blocks []Block
}

type Tool struct {
	Name, Description string
	Schema            json.RawMessage
	Strict            bool
}

// ToolChoice.Mode is auto, none, any (some tool) or tool (the one called Name).
type ToolChoice struct{ Mode, Name string }

// Format is a structured-output request: json_object (any JSON object) or json_schema.
type Format struct {
	Kind   string
	Name   string
	Schema json.RawMessage
	Strict bool
}

// Chat is the normalized request.
type Chat struct {
	Model           string
	System          []string // leading system instructions, in order
	Msgs            []Msg
	Tools           []Tool
	ToolChoice      *ToolChoice
	NoParallelTools bool
	MaxTokens       int // 0 = absent
	Temperature     *float64
	TopP            *float64
	Stop            []string
	Stream          bool
	Format          *Format
	ReasoningEffort string
}

// Usage keeps "unknown" apart from zero.
type Usage struct {
	Known                            bool
	Prompt, Completion               int // Prompt includes cached tokens
	CacheRead, CacheWrite, Reasoning int
}

// Reply is the normalized non-streaming answer. Stop uses the OpenAI vocabulary: stop, length, tool_calls, content_filter.
type Reply struct {
	ID, Model string
	Blocks    []Block
	Stop      string
	Usage     Usage
}

// Text returns the concatenated text blocks.
func (r Reply) Text() string {
	var b bytes.Buffer
	for _, bl := range r.Blocks {
		if bl.Type == "text" {
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

func objectKeys(body []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, errors.New("request body is not a JSON object")
	}
	return m, nil
}

// take removes key from m, so what is left at the end is exactly what the parser did not understand.
func take(m map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	v, ok := m[key]
	if ok {
		delete(m, key)
	}
	return v, ok
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" }

func decode(raw json.RawMessage, v any, field string) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: %s has the wrong type", ErrBadInput, field)
	}
	return nil
}

func firstKey(m map[string]json.RawMessage) string {
	best := ""
	for k := range m {
		if best == "" || k < best {
			best = k
		}
	}
	return best
}

func jsonObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 1 && t[0] == '{'
}

func marshal(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
