package llm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Streaming is a bounded SSE state machine. Nothing is skipped silently (an unknown content block or delta is an
// error), a stream that ends early gets an explicit error event and never a synthetic completion, and a missing usage
// stays "unknown".

const (
	maxSSELine   = 1 << 20 // one event larger than this ends the stream with an error
	maxStreamBlk = 256     // content blocks / tool calls per message
)

var (
	ErrStreamTruncated = errors.New("upstream stream ended before it completed")
	ErrStreamUpstream  = errors.New("upstream sent an error event")
	ErrStreamProtocol  = errors.New("upstream stream is not in the expected format")
)

type sseEvent struct{ Event, Data string }

// sseReader yields events one at a time with bounded memory.
type sseReader struct{ sc *bufio.Scanner }

func newSSEReader(r io.Reader) *sseReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxSSELine)
	return &sseReader{sc: sc}
}

// next returns io.EOF at a clean end of input. A final event without its blank line is delivered.
func (s *sseReader) next() (sseEvent, error) {
	var ev sseEvent
	var data []string
	have := false
	size := 0
	for s.sc.Scan() {
		line := s.sc.Text()
		if size += len(line) + 1; size > maxSSELine { // the whole event is bounded, not only each line
			return ev, bufio.ErrTooLong
		}
		switch {
		case line == "":
			if have {
				ev.Data = strings.Join(data, "\n")
				return ev, nil
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			ev.Event, have = strings.TrimSpace(line[6:]), true
		case strings.HasPrefix(line, "data:"):
			data, have = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")), true
		}
	}
	if err := s.sc.Err(); err != nil {
		return ev, err
	}
	if have {
		// An event cut off before its blank line is delivered only if it is complete in itself (some providers omit
		// the last blank line); a fragment is dropped, which the callers then see as a truncated stream.
		ev.Data = strings.Join(data, "\n")
		if ev.Data == "[DONE]" || json.Valid([]byte(ev.Data)) {
			return ev, nil
		}
	}
	return ev, io.EOF
}

type sseWriter struct {
	w io.Writer
	f http.Flusher
}

func newSSEWriter(w io.Writer) *sseWriter {
	f, _ := w.(http.Flusher)
	return &sseWriter{w: w, f: f}
}

func (s *sseWriter) event(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if name != "" {
		buf.WriteString("event: " + name + "\n")
	}
	buf.WriteString("data: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	if _, err := s.w.Write(buf.Bytes()); err != nil {
		return err
	}
	if s.f != nil {
		s.f.Flush()
	}
	return nil
}

func (s *sseWriter) raw(text string) error {
	if _, err := io.WriteString(s.w, text); err != nil {
		return err
	}
	if s.f != nil {
		s.f.Flush()
	}
	return nil
}

// ---- Anthropic stream -> OpenAI chunks ----

// AnthStreamToOpenAI converts an Anthropic message stream into OpenAI chat.completion.chunk events. includeUsage
// adds the final usage chunk (only callers that asked for it get it: some clients choke on an empty-choices chunk).
func AnthStreamToOpenAI(r io.Reader, w io.Writer, model string, includeUsage bool) (Usage, error) {
	out := newSSEWriter(w)
	in := newSSEReader(r)
	var (
		id, finish       = "chatcmpl-cammut", ""
		created          = time.Now().Unix()
		toolIdx          = map[int]int{}
		toolArgs         = map[int]bool{} // tool blocks that streamed any argument fragment
		nextTool         int
		inTok, outTok    int
		cacheR, cacheW   int
		haveIn, haveOut  bool
		stopped, started bool
	)
	chunk := func(delta map[string]any, fin any) map[string]any {
		return map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": fin}}}
	}
	usage := func() Usage {
		if haveIn && haveOut {
			return Usage{Known: true, Prompt: inTok + cacheR + cacheW, Completion: outTok, CacheRead: cacheR, CacheWrite: cacheW}
		}
		return Usage{}
	}
	fail := func(cause error, msg string) (Usage, error) {
		_ = out.event("", map[string]any{"error": map[string]any{"message": msg, "type": "upstream_error", "code": "upstream_stream_failed"}})
		return usage(), cause
	}
loop:
	for {
		ev, err := in.next()
		if err == io.EOF {
			if !stopped {
				return fail(ErrStreamTruncated, "the provider's stream ended before it completed")
			}
			break
		}
		if err != nil {
			return fail(ErrStreamProtocol, "the provider's stream could not be read")
		}
		if ev.Data == "" {
			continue
		}
		var d map[string]json.RawMessage
		if json.Unmarshal([]byte(ev.Data), &d) != nil {
			return fail(ErrStreamProtocol, "the provider's stream is not in the expected format")
		}
		var typ string
		_ = json.Unmarshal(d["type"], &typ)
		if typ == "" {
			typ = ev.Event
		}
		switch typ {
		case "ping":
		case "error":
			return fail(ErrStreamUpstream, "the provider reported an error during the stream")
		case "message_start":
			var m struct {
				Message struct {
					ID    string `json:"id"`
					Usage struct {
						In    *int `json:"input_tokens"`
						Out   *int `json:"output_tokens"`
						CRead int  `json:"cache_read_input_tokens"`
						CNew  int  `json:"cache_creation_input_tokens"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(ev.Data), &m) != nil {
				return fail(ErrStreamProtocol, "bad message_start")
			}
			if m.Message.ID != "" {
				id = "chatcmpl-" + strings.TrimPrefix(m.Message.ID, "msg_")
			}
			if m.Message.Usage.In != nil {
				inTok, haveIn = *m.Message.Usage.In, true
			}
			if m.Message.Usage.Out != nil {
				outTok, haveOut = *m.Message.Usage.Out, true
			}
			cacheR, cacheW = m.Message.Usage.CRead, m.Message.Usage.CNew
			started = true
			if err := out.event("", chunk(map[string]any{"role": "assistant", "content": ""}, nil)); err != nil {
				return usage(), err
			}
		case "content_block_start":
			var b struct {
				Index int `json:"index"`
				Block struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"content_block"`
			}
			if !started || json.Unmarshal([]byte(ev.Data), &b) != nil {
				return fail(ErrStreamProtocol, "bad content_block_start")
			}
			switch b.Block.Type {
			case "text":
			case "tool_use":
				if nextTool >= maxStreamBlk {
					return fail(ErrStreamProtocol, "too many tool calls")
				}
				toolIdx[b.Index] = nextTool
				call := map[string]any{"index": nextTool, "id": b.Block.ID, "type": "function", "function": map[string]any{"name": b.Block.Name, "arguments": ""}}
				nextTool++
				if err := out.event("", chunk(map[string]any{"tool_calls": []any{call}}, nil)); err != nil {
					return usage(), err
				}
			default:
				return fail(ErrStreamProtocol, "the provider sent a content block that cannot be translated")
			}
		case "content_block_delta":
			var b struct {
				Index int `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if json.Unmarshal([]byte(ev.Data), &b) != nil {
				return fail(ErrStreamProtocol, "bad content_block_delta")
			}
			switch b.Delta.Type {
			case "text_delta":
				if b.Delta.Text != "" {
					if err := out.event("", chunk(map[string]any{"content": b.Delta.Text}, nil)); err != nil {
						return usage(), err
					}
				}
			case "input_json_delta":
				ti, ok := toolIdx[b.Index]
				if !ok {
					return fail(ErrStreamProtocol, "tool arguments for an unknown block")
				}
				if b.Delta.PartialJSON != "" {
					toolArgs[b.Index] = true
					call := map[string]any{"index": ti, "function": map[string]any{"arguments": b.Delta.PartialJSON}}
					if err := out.event("", chunk(map[string]any{"tool_calls": []any{call}}, nil)); err != nil {
						return usage(), err
					}
				}
			default:
				return fail(ErrStreamProtocol, "the provider sent a delta that cannot be translated")
			}
		case "content_block_stop":
			var b struct {
				Index int `json:"index"`
			}
			if json.Unmarshal([]byte(ev.Data), &b) == nil {
				if ti, isTool := toolIdx[b.Index]; isTool && !toolArgs[b.Index] {
					toolArgs[b.Index] = true // a tool without arguments must still parse as JSON
					call := map[string]any{"index": ti, "function": map[string]any{"arguments": "{}"}}
					if err := out.event("", chunk(map[string]any{"tool_calls": []any{call}}, nil)); err != nil {
						return usage(), err
					}
				}
			}
		case "message_delta":
			var m struct {
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					In    *int `json:"input_tokens"`
					Out   *int `json:"output_tokens"`
					CRead *int `json:"cache_read_input_tokens"`
					CNew  *int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(ev.Data), &m) != nil {
				return fail(ErrStreamProtocol, "bad message_delta")
			}
			if m.Delta.StopReason != "" {
				f, err := anthStopToNormal(m.Delta.StopReason)
				if err != nil {
					return fail(ErrStreamProtocol, "unsupported stop reason")
				}
				finish = f
			}
			if m.Usage.In != nil { // cumulative
				inTok, haveIn = *m.Usage.In, true
			}
			if m.Usage.Out != nil {
				outTok, haveOut = *m.Usage.Out, true
			}
			if m.Usage.CRead != nil {
				cacheR = *m.Usage.CRead
			}
			if m.Usage.CNew != nil {
				cacheW = *m.Usage.CNew
			}
		case "message_stop":
			if finish == "" {
				finish = "stop"
			}
			if err := out.event("", chunk(map[string]any{}, finish)); err != nil {
				return usage(), err
			}
			stopped = true
			break loop
		default:
			// an unknown EVENT (not content) is skipped, as the Anthropic docs ask clients to do
		}
	}
	u := usage()
	if includeUsage && u.Known {
		_ = out.event("", map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": model, "choices": []any{},
			"usage": map[string]any{"prompt_tokens": u.Prompt, "completion_tokens": u.Completion, "total_tokens": u.Prompt + u.Completion}})
	}
	if err := out.raw("data: [DONE]\n\n"); err != nil {
		return u, err
	}
	return u, nil
}

// ---- OpenAI chunks -> Anthropic stream ----

// OpenAIStreamToAnth converts an OpenAI chat.completion.chunk stream into Anthropic message events.
func OpenAIStreamToAnth(r io.Reader, w io.Writer, model string) (Usage, error) {
	out := newSSEWriter(w)
	in := newSSEReader(r)
	var (
		started   bool
		blockKind string // "", text, tool
		blockIdx  = -1
		nextIdx   int
		toolMap   = map[int]int{} // OpenAI tool index -> Anthropic block index
		openTool  = -1            // OpenAI tool index of the open tool block
		finish    string
		u         Usage
		sawDone   bool
		id        = "msg_cammut"
	)
	ev := func(name string, v map[string]any) error { v["type"] = name; return out.event(name, v) }
	fail := func(cause error, msg string) (Usage, error) {
		_ = ev("error", map[string]any{"error": map[string]any{"type": "api_error", "message": msg}})
		return u, cause
	}
	start := func() error {
		started = true
		return ev("message_start", map[string]any{"message": map[string]any{"id": id, "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 0, "output_tokens": 0}}})
	}
	closeBlock := func() error {
		if blockKind == "" {
			return nil
		}
		err := ev("content_block_stop", map[string]any{"index": blockIdx})
		blockKind, openTool = "", -1
		return err
	}
	for {
		e, err := in.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(ErrStreamProtocol, "the provider's stream could not be read")
		}
		if e.Data == "" {
			continue
		}
		if strings.TrimSpace(e.Data) == "[DONE]" {
			sawDone = true
			break
		}
		var c struct {
			ID      string          `json:"id"`
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				P       *int `json:"prompt_tokens"`
				C       *int `json:"completion_tokens"`
				Details struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(e.Data), &c) != nil {
			return fail(ErrStreamProtocol, "the provider's stream is not in the expected format")
		}
		if !isNull(c.Error) {
			return fail(ErrStreamUpstream, "the provider reported an error during the stream")
		}
		if c.ID != "" && !started {
			id = "msg_" + anthID(strings.TrimPrefix(c.ID, "chatcmpl-"))
		}
		if c.Usage != nil && c.Usage.P != nil && c.Usage.C != nil {
			u = Usage{Known: true, Prompt: *c.Usage.P, Completion: *c.Usage.C, CacheRead: c.Usage.Details.Cached}
		}
		if len(c.Choices) > 1 {
			return fail(ErrStreamProtocol, "the provider streamed more than one choice")
		}
		if !started {
			if err := start(); err != nil {
				return u, err
			}
		}
		for _, ch := range c.Choices {
			if t := ch.Delta.Content; t != "" {
				if blockKind != "text" {
					if err := closeBlock(); err != nil {
						return u, err
					}
					blockKind, blockIdx = "text", nextIdx
					nextIdx++
					if err := ev("content_block_start", map[string]any{"index": blockIdx, "content_block": map[string]any{"type": "text", "text": ""}}); err != nil {
						return u, err
					}
				}
				if err := ev("content_block_delta", map[string]any{"index": blockIdx, "delta": map[string]any{"type": "text_delta", "text": t}}); err != nil {
					return u, err
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				ai, known := toolMap[tc.Index]
				if !known {
					if len(toolMap) >= maxStreamBlk {
						return fail(ErrStreamProtocol, "too many tool calls")
					}
					if err := closeBlock(); err != nil {
						return u, err
					}
					callID := tc.ID
					if callID == "" {
						callID = fmt.Sprintf("call_%d", tc.Index)
					}
					blockKind, blockIdx, openTool = "tool", nextIdx, tc.Index
					ai = nextIdx
					toolMap[tc.Index] = ai
					nextIdx++
					if err := ev("content_block_start", map[string]any{"index": ai, "content_block": map[string]any{"type": "tool_use", "id": anthID(callID), "name": tc.Function.Name, "input": map[string]any{}}}); err != nil {
						return u, err
					}
				} else if openTool != tc.Index {
					return fail(ErrStreamProtocol, "interleaved tool-call fragments cannot be translated")
				}
				if tc.Function.Arguments != "" {
					if err := ev("content_block_delta", map[string]any{"index": ai, "delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Function.Arguments}}); err != nil {
						return u, err
					}
				}
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				f, err := oaiStopToNormal(*ch.FinishReason)
				if err != nil {
					return fail(ErrStreamProtocol, "unsupported finish reason")
				}
				finish = f
				if err := closeBlock(); err != nil {
					return u, err
				}
			}
		}
	}
	if finish == "" {
		_ = sawDone
		return fail(ErrStreamTruncated, "the provider's stream ended before it completed")
	}
	if err := closeBlock(); err != nil {
		return u, err
	}
	stop := map[string]string{"stop": "end_turn", "length": "max_tokens", "tool_calls": "tool_use", "content_filter": "refusal"}[finish]
	outTok := u.Completion
	if err := ev("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": outTok}}); err != nil {
		return u, err
	}
	if err := ev("message_stop", map[string]any{}); err != nil {
		return u, err
	}
	return u, nil
}

// ---- pass-through usage tap ----

// StreamTap watches a same-protocol stream as it passes, to learn its usage and whether it completed. It never
// alters or delays the bytes.
type StreamTap struct {
	kind     string // provider protocol: openai | anthropic
	line     []byte
	skipping bool
	usage    Usage
	inTok    int
	haveIn   bool
	cacheR   int
	cacheW   int
	done     bool
	gotStop  bool
}

func NewStreamTap(kind string) *StreamTap { return &StreamTap{kind: kind} }

// Write implements io.Writer; it always accepts every byte.
func (t *StreamTap) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' {
			if !t.skipping {
				t.handle(t.line)
			}
			t.line, t.skipping = t.line[:0], false
			continue
		}
		if t.skipping {
			continue
		}
		if len(t.line) >= maxSSELine {
			t.skipping, t.line = true, t.line[:0]
			continue
		}
		t.line = append(t.line, b)
	}
	return len(p), nil
}

func (t *StreamTap) handle(line []byte) {
	line = bytes.TrimRight(line, "\r")
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(line[5:])
	if string(data) == "[DONE]" {
		t.done = true
		return
	}
	if t.kind == "openai" {
		var c struct {
			Usage *struct {
				P *int `json:"prompt_tokens"`
				C *int `json:"completion_tokens"`
			} `json:"usage"`
			Choices []struct {
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal(data, &c) != nil {
			return
		}
		if c.Usage != nil && c.Usage.P != nil && c.Usage.C != nil {
			t.usage = Usage{Known: true, Prompt: *c.Usage.P, Completion: *c.Usage.C}
		}
		for _, ch := range c.Choices {
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				t.gotStop = true
			}
		}
		return
	}
	var m struct {
		Type    string `json:"type"`
		Message struct {
			Usage struct {
				In    *int `json:"input_tokens"`
				CRead int  `json:"cache_read_input_tokens"`
				CNew  int  `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Usage struct {
			Out *int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.Type {
	case "message_start":
		if m.Message.Usage.In != nil {
			t.inTok, t.haveIn, t.cacheR, t.cacheW = *m.Message.Usage.In, true, m.Message.Usage.CRead, m.Message.Usage.CNew
		}
	case "message_delta":
		if m.Usage.Out != nil && t.haveIn {
			t.usage = Usage{Known: true, Prompt: t.inTok + t.cacheR + t.cacheW, Completion: *m.Usage.Out, CacheRead: t.cacheR, CacheWrite: t.cacheW}
		}
	case "message_stop":
		t.done = true
	}
}

// Usage is what the stream reported (Known=false when it reported nothing).
func (t *StreamTap) Usage() Usage { return t.usage }

// Complete reports whether the stream ended the way its protocol ends (OpenAI: [DONE] or a finish reason; Anthropic: message_stop).
func (t *StreamTap) Complete() bool { return t.done || (t.kind == "openai" && t.gotStop) }
