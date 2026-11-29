package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

const anthFixture = `event: message_start
data: {"type":"message_start","message":{"id":"msg_01","type":"message","role":"assistant","content":[],"usage":{"input_tokens":12,"output_tokens":1,"cache_read_input_tokens":5}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: ping
data: {"type":"ping"}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}

event: message_stop
data: {"type":"message_stop"}

`

type flushRecorder struct {
	bytes.Buffer
	flushes int
}

func (f *flushRecorder) Flush() { f.flushes++ }

func sseData(t *testing.T, s string) []string {
	t.Helper()
	var out []string
	for _, blk := range strings.Split(s, "\n\n") {
		for _, l := range strings.Split(blk, "\n") {
			if strings.HasPrefix(l, "data: ") {
				out = append(out, strings.TrimPrefix(l, "data: "))
			}
		}
	}
	return out
}

// oaiAccum folds OpenAI chunks the way an SDK does: text appended, tool calls merged by index.
type oaiAccum struct {
	text   string
	finish string
	calls  map[int]*[3]string // id, name, arguments
	usage  map[string]float64
	nChunk int
}

func accumulate(t *testing.T, events []string) oaiAccum {
	t.Helper()
	a := oaiAccum{calls: map[int]*[3]string{}}
	for _, e := range events {
		if e == "[DONE]" {
			continue
		}
		var c struct {
			Object  string `json:"object"`
			Model   string `json:"model"`
			Error   any    `json:"error"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int                              `json:"index"`
						ID       string                           `json:"id"`
						Function struct{ Name, Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage map[string]float64 `json:"usage"`
		}
		if json.Unmarshal([]byte(e), &c) != nil {
			t.Fatalf("bad chunk %s", e)
		}
		if c.Error != nil {
			continue
		}
		if c.Object != "chat.completion.chunk" || c.Model != "role:scribe" {
			t.Fatalf("bad chunk %s", e)
		}
		a.nChunk++
		if c.Usage != nil {
			a.usage = c.Usage
		}
		for _, ch := range c.Choices {
			a.text += ch.Delta.Content
			for _, tc := range ch.Delta.ToolCalls {
				cur := a.calls[tc.Index]
				if cur == nil {
					cur = &[3]string{}
					a.calls[tc.Index] = cur
				}
				if tc.ID != "" {
					cur[0] = tc.ID
				}
				if tc.Function.Name != "" {
					cur[1] = tc.Function.Name
				}
				cur[2] += tc.Function.Arguments
			}
			if ch.FinishReason != nil {
				a.finish = *ch.FinishReason
			}
		}
	}
	return a
}

func TestAnthropicStreamBecomesOpenAIChunks(t *testing.T) {
	var out flushRecorder
	u, err := AnthStreamToOpenAI(strings.NewReader(anthFixture), &out, "role:scribe", true)
	if err != nil || !u.Known || u.Prompt != 17 || u.Completion != 2 || u.CacheRead != 5 {
		t.Fatalf("%+v %v", u, err)
	}
	ev := sseData(t, out.String())
	if ev[len(ev)-1] != "[DONE]" || strings.Count(out.String(), "[DONE]") != 1 {
		t.Fatal("exactly one [DONE], last")
	}
	a := accumulate(t, ev)
	if a.text != "Hello" || a.finish != "stop" || a.usage["prompt_tokens"] != 17 || a.usage["total_tokens"] != 19 {
		t.Fatalf("%+v", a)
	}
	if out.flushes < len(ev)-1 {
		t.Fatalf("flush per event: %d flushes for %d events", out.flushes, len(ev))
	}
	// callers that did not ask for usage do not get the empty-choices chunk
	var out2 bytes.Buffer
	AnthStreamToOpenAI(strings.NewReader(anthFixture), &out2, "role:scribe", false)
	if strings.Contains(out2.String(), `"usage"`) {
		t.Fatal("no usage chunk unless asked for")
	}
}

func TestAnthropicToolUseStreamsAsFragmentedToolCalls(t *testing.T) {
	in := `event: message_start
data: {"type":"message_start","message":{"id":"msg_02","usage":{"input_tokens":3,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me look."}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"ci"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"ty\":\"Pa"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"ris\"}"}}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_2","name":"weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Rome\"}"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":40}}

event: message_stop
data: {"type":"message_stop"}

`
	var out bytes.Buffer
	u, err := AnthStreamToOpenAI(strings.NewReader(in), &out, "role:scribe", false)
	if err != nil || u.Completion != 40 {
		t.Fatalf("%+v %v", u, err)
	}
	a := accumulate(t, sseData(t, out.String()))
	if a.text != "Let me look." || a.finish != "tool_calls" || len(a.calls) != 2 {
		t.Fatalf("%+v", a)
	}
	if c := a.calls[0]; c[0] != "toolu_1" || c[1] != "weather" || c[2] != `{"city":"Paris"}` {
		t.Fatalf("call 0: %v", *c)
	}
	if c := a.calls[1]; c[0] != "toolu_2" || c[2] != `{"city":"Rome"}` {
		t.Fatalf("call 1 (OpenAI indexes count tool calls, not blocks): %v", *c)
	}
}

func TestBrokenAnthropicStreamsEndWithOneErrorEventAndNeverASyntheticCompletion(t *testing.T) {
	cut := anthFixture[:strings.Index(anthFixture, "event: message_delta")]
	cases := map[string]struct {
		in   string
		want error
	}{
		"premature EOF":   {cut, ErrStreamTruncated},
		"cut mid event":   {cut + "event: message_delta\ndata: {\"type\":\"mess", ErrStreamTruncated},
		"error event":     {cut + "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded sk-LEAK\"}}\n\n", ErrStreamUpstream},
		"thinking block":  {strings.Replace(cut, `"type":"text","text":""}`, `"type":"thinking","thinking":""}`, 1), ErrStreamProtocol},
		"thinking delta":  {strings.Replace(cut, `"type":"text_delta","text":"Hel"`, `"type":"thinking_delta","thinking":"Hel"`, 1), ErrStreamProtocol},
		"not json":        {"data: nope\n\n", ErrStreamProtocol},
		"oversized event": {"data: " + strings.Repeat("a", maxSSELine+10) + "\n\n", ErrStreamProtocol},
	}
	for name, c := range cases {
		var out bytes.Buffer
		_, err := AnthStreamToOpenAI(strings.NewReader(c.in), &out, "role:scribe", true)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v want %v", name, err, c.want)
		}
		s := out.String()
		if strings.Contains(s, "[DONE]") || strings.Contains(s, `"finish_reason":"stop"`) || strings.Contains(s, "LEAK") {
			t.Errorf("%s: a failed stream must not complete or echo provider text: %s", name, s)
		}
		if n := strings.Count(s, `"upstream_stream_failed"`); n != 1 {
			t.Errorf("%s: want exactly one error event, got %d", name, n)
		}
	}
	// a provider that never reports usage leaves it unknown and sends no usage chunk
	noUsage := strings.Replace(strings.Replace(anthFixture, `,"usage":{"output_tokens":2}`, "", 1), `"usage":{"input_tokens":12,"output_tokens":1,"cache_read_input_tokens":5}`, `"usage":{}`, 1)
	var out bytes.Buffer
	u, err := AnthStreamToOpenAI(strings.NewReader(noUsage), &out, "role:scribe", true)
	if err != nil || u.Known || strings.Contains(out.String(), `"usage"`) {
		t.Fatalf("missing usage must stay unknown, not zero: %+v %v", u, err)
	}
}

const oaiText = `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}

data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"Hel"}}]}

data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"lo"}}]}

data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":2}}

data: [DONE]

`

func anthEvents(t *testing.T, s string) []string {
	t.Helper()
	var names []string
	for _, blk := range strings.Split(s, "\n\n") {
		for _, l := range strings.Split(blk, "\n") {
			if strings.HasPrefix(l, "event: ") {
				names = append(names, strings.TrimPrefix(l, "event: "))
			}
		}
	}
	return names
}

func TestOpenAIStreamBecomesAnthropicEvents(t *testing.T) {
	var out flushRecorder
	u, err := OpenAIStreamToAnth(strings.NewReader(oaiText), &out, "role:scribe")
	if err != nil || !u.Known || u.Prompt != 12 || u.Completion != 2 {
		t.Fatalf("%+v %v", u, err)
	}
	got := strings.Join(anthEvents(t, out.String()), ",")
	if got != "message_start,content_block_start,content_block_delta,content_block_delta,content_block_stop,message_delta,message_stop" {
		t.Fatalf("event sequence: %s", got)
	}
	if !strings.Contains(out.String(), `"stop_reason":"end_turn"`) || !strings.Contains(out.String(), `"output_tokens":2`) || !strings.Contains(out.String(), `"model":"role:scribe"`) {
		t.Fatalf("%s", out.String())
	}
	if out.flushes < 7 {
		t.Fatalf("flush per event: %d", out.flushes)
	}
}

func TestOpenAIToolCallFragmentsBecomeToolUseBlocks(t *testing.T) {
	in := `data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"Checking."}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"weather","arguments":""}}]}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Rome\"}"}}]}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	var out bytes.Buffer
	if _, err := OpenAIStreamToAnth(strings.NewReader(in), &out, "m"); err != nil {
		t.Fatal(err)
	}
	args := map[int]string{}
	names := map[int]string{}
	for _, e := range sseData(t, out.String()) {
		var ev struct {
			Type  string                          `json:"type"`
			Index int                             `json:"index"`
			Block struct{ Type, ID, Name string } `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
		}
		json.Unmarshal([]byte(e), &ev)
		if ev.Type == "content_block_start" && ev.Block.Type == "tool_use" {
			names[ev.Index] = ev.Block.ID + ":" + ev.Block.Name
		}
		if ev.Delta.Type == "input_json_delta" {
			args[ev.Index] += ev.Delta.PartialJSON
		}
		if ev.Type == "message_delta" && ev.Delta.StopReason != "tool_use" {
			t.Fatalf("stop reason: %s", e)
		}
	}
	if names[1] != "call_a:weather" || args[1] != `{"city":"Paris"}` || names[2] != "call_b:weather" || args[2] != `{"city":"Rome"}` {
		t.Fatalf("names=%v args=%v\n%s", names, args, out.String())
	}
	// interleaved fragments (call 0 resumes after call 1 started) cannot be represented: explicit error
	bad := in + ""
	bad = strings.Replace(bad, `data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, `data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"x"}}]}}]}`, 1)
	var out2 bytes.Buffer
	if _, err := OpenAIStreamToAnth(strings.NewReader(bad), &out2, "m"); !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("interleaving: %v", err)
	}
}

func TestBrokenOpenAIStreamsEndWithAnErrorEvent(t *testing.T) {
	for name, in := range map[string]string{
		"no finish":      oaiText[:strings.Index(oaiText, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish")],
		"provider error": `data: {"error":{"message":"boom sk-LEAK"}}` + "\n\n",
		"not json":       "data: nope\n\n",
	} {
		var out bytes.Buffer
		_, err := OpenAIStreamToAnth(strings.NewReader(in), &out, "m")
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
		s := out.String()
		if strings.Contains(s, "message_stop") || strings.Contains(s, "LEAK") || strings.Count(s, "event: error") != 1 {
			t.Errorf("%s: %s", name, s)
		}
	}
	// a stream with a finish reason but no [DONE] is complete (providers differ); one without a finish reason is not
	var out bytes.Buffer
	noDone := strings.Replace(oaiText, "data: [DONE]\n\n", "", 1)
	if _, err := OpenAIStreamToAnth(strings.NewReader(noDone), &out, "m"); err != nil || !strings.Contains(out.String(), "message_stop") {
		t.Fatalf("%v", err)
	}
}

func TestStreamTapReadsUsageAndCompletionWithoutTouchingBytes(t *testing.T) {
	for kind, in := range map[string]string{"openai": oaiText, "anthropic": anthFixture} {
		tap := NewStreamTap(kind)
		var sink bytes.Buffer
		n, err := io.Copy(&sink, io.TeeReader(strings.NewReader(in), tap))
		if err != nil || int(n) != len(in) || sink.String() != in {
			t.Fatal("bytes must pass untouched")
		}
		if !tap.Complete() || !tap.Usage().Known || tap.Usage().Completion != 2 {
			t.Fatalf("%s: %+v complete=%v", kind, tap.Usage(), tap.Complete())
		}
	}
	cut := NewStreamTap("anthropic")
	cut.Write([]byte(anthFixture[:len(anthFixture)/2]))
	if cut.Complete() {
		t.Fatal("half a stream is not complete")
	}
	huge := NewStreamTap("openai")
	huge.Write([]byte("data: " + strings.Repeat("x", 3*maxSSELine) + "\n" + "data: [DONE]\n"))
	if !huge.Complete() {
		t.Fatal("an oversized line is skipped, not fatal")
	}
}
