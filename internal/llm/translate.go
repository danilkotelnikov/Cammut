package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

// Limits used when a call names a model directly instead of a role.
const (
	DirectDefaultMaxTokens = 4096
	DirectMaxOutputTokens  = 32768
)

// PrepOpts says how to turn a caller's request into a request for one target.
type PrepOpts struct {
	Model      string // the target's model id
	DefaultMax int    // output tokens when the caller names none
	MaxCeil    int    // hard ceiling on output tokens (0 = none)
}

// Prepared is a request ready to send to one target plus what is needed to read the answer.
type Prepared struct {
	Body           []byte
	Translated     bool
	Stream         bool
	MaxOut         int  // output tokens the request may produce (the ceiling is applied)
	InEst          int  // conservative estimate of input tokens
	BestEffortJSON bool // a json_object request carried by a prompt sentence only
	Schema         json.RawMessage
}

func clampEffort(e string, p Profile) string {
	if p.ReasoningEffortFloor != "" && (e == "minimal" || e == "none") {
		return p.ReasoningEffortFloor
	}
	return e
}

// adaptOpenAI applies the model id, the output-token rules and the profile to an OpenAI body, keeping every other
// field byte-for-byte.
func adaptOpenAI(body []byte, o PrepOpts, prof Profile) ([]byte, int, bool, error) {
	m, err := objectKeys(body)
	if err != nil {
		return nil, 0, false, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	m["model"] = marshal(o.Model)
	asked := 0
	key := ""
	for _, k := range []string{"max_completion_tokens", "max_tokens"} {
		if raw, ok := m[k]; ok && !isNull(raw) {
			var n int
			if err := json.Unmarshal(raw, &n); err != nil || n < 0 {
				return nil, 0, false, fmt.Errorf("%w: %s must be a non-negative integer", ErrBadInput, k)
			}
			if asked == 0 {
				asked, key = n, k
			}
		}
		delete(m, k)
	}
	eff := asked
	if eff == 0 {
		eff = o.DefaultMax
	}
	if o.MaxCeil > 0 && (eff == 0 || eff > o.MaxCeil) {
		eff = o.MaxCeil
	}
	if eff > 0 {
		name := prof.MaxTokensParam
		if name == "" {
			name = key
		}
		if name == "" {
			name = "max_tokens"
		}
		m[name] = marshal(eff)
	}
	if prof.DropSampling {
		delete(m, "temperature")
		delete(m, "top_p")
	} else {
		if prof.Temperature != nil {
			if _, has := m["temperature"]; !has {
				m["temperature"] = marshal(*prof.Temperature)
			}
		}
		if prof.TopP != nil {
			if _, has := m["top_p"]; !has {
				m["top_p"] = marshal(*prof.TopP)
			}
		}
	}
	if raw, ok := m["reasoning_effort"]; ok {
		var e string
		_ = json.Unmarshal(raw, &e)
		if prof.StripReasoningEffort {
			delete(m, "reasoning_effort")
		} else if e2 := clampEffort(e, prof); e2 != e {
			m["reasoning_effort"] = marshal(e2)
		}
	} else if prof.ReasoningEffort != "" && !prof.StripReasoningEffort {
		m["reasoning_effort"] = marshal(clampEffort(prof.ReasoningEffort, prof))
	}
	if prof.CompactToolOutput {
		if rawMsgs, ok := m["messages"]; ok {
			var msgs []map[string]json.RawMessage
			if json.Unmarshal(rawMsgs, &msgs) == nil {
				changed := false
				for i := range msgs {
					var role string
					if r, ok := msgs[i]["role"]; ok {
						_ = json.Unmarshal(r, &role)
					}
					if role == "tool" {
						var content string
						if c, ok := msgs[i]["content"]; ok && json.Unmarshal(c, &content) == nil && len(content) > 4000 {
							msgs[i]["content"] = marshal(CompactToolPayload(content, 4000))
							changed = true
						}
					}
				}
				if changed {
					m["messages"] = marshal(msgs)
				}
			}
		}
	}
	stream := false
	if raw, ok := m["stream"]; ok {
		_ = json.Unmarshal(raw, &stream)
	}
	if stream {
		// ask for the usage chunk so a stream can be accounted
		so := map[string]json.RawMessage{}
		if raw, ok := m["stream_options"]; ok {
			_ = json.Unmarshal(raw, &so)
		}
		so["include_usage"] = json.RawMessage("true")
		m["stream_options"] = marshal(so)
	} else {
		delete(m, "stream_options")
	}
	out, err := json.Marshal(m)
	return out, eff, stream, err
}

func adaptAnthropic(body []byte, o PrepOpts) ([]byte, int, bool, error) {
	m, err := objectKeys(body)
	if err != nil {
		return nil, 0, false, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	m["model"] = marshal(o.Model)
	asked := 0
	if raw, ok := m["max_tokens"]; ok && !isNull(raw) {
		if err := json.Unmarshal(raw, &asked); err != nil || asked < 0 {
			return nil, 0, false, fmt.Errorf("%w: max_tokens must be a non-negative integer", ErrBadInput)
		}
	}
	eff := asked
	if eff == 0 {
		eff = o.DefaultMax
	}
	if o.MaxCeil > 0 && (eff == 0 || eff > o.MaxCeil) {
		eff = o.MaxCeil
	}
	if eff == 0 {
		eff = DirectDefaultMaxTokens
	}
	m["max_tokens"] = marshal(eff)
	stream := false
	if raw, ok := m["stream"]; ok {
		_ = json.Unmarshal(raw, &stream)
	}
	out, err := json.Marshal(m)
	return out, eff, stream, err
}

func estIn(body []byte) int { return len(body)/3 + 1 }

// Prepare builds the request for target t from a body in the caller's protocol.
func Prepare(callerProto string, body []byte, t Target, o PrepOpts) (Prepared, error) {
	prof := t.Provider.Profile.Merge(t.Model.Profile)
	kind := t.Provider.Kind
	var p Prepared
	if callerProto == kind {
		var err error
		if kind == "openai" {
			p.Body, p.MaxOut, p.Stream, err = adaptOpenAI(body, o, prof)
		} else {
			p.Body, p.MaxOut, p.Stream, err = adaptAnthropic(body, o)
		}
		p.InEst = estIn(p.Body)
		return p, err
	}
	var c Chat
	var err error
	if callerProto == "openai" {
		c, err = ParseOpenAI(body)
	} else {
		c, err = ParseAnthropic(body)
	}
	if err != nil {
		return p, err
	}
	c.Model = o.Model
	p.Translated, p.Stream = true, c.Stream
	if c.Format != nil && c.Format.Kind == "json_schema" {
		p.Schema = c.Format.Schema
	}
	var out []byte
	if kind == "anthropic" {
		out, p.BestEffortJSON, err = c.ToAnthropic(DirectDefaultMaxTokens)
		if err != nil {
			return p, err
		}
		out, p.MaxOut, _, err = adaptAnthropic(out, o)
	} else {
		out, err = c.ToOpenAI()
		if err != nil {
			return p, err
		}
		out, p.MaxOut, _, err = adaptOpenAI(out, o, prof)
	}
	p.Body, p.InEst = out, estIn(out)
	return p, err
}

// usageOnly reads token counts from an answer in the provider's own protocol.
func usageOnly(kind string, body []byte) Usage {
	if kind == "openai" {
		var in struct {
			Usage *struct {
				P *int `json:"prompt_tokens"`
				C *int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &in) == nil && in.Usage != nil && in.Usage.P != nil && in.Usage.C != nil {
			return Usage{Known: true, Prompt: *in.Usage.P, Completion: *in.Usage.C}
		}
		return Usage{}
	}
	var in struct {
		Usage *struct {
			I     *int `json:"input_tokens"`
			O     *int `json:"output_tokens"`
			CRead int  `json:"cache_read_input_tokens"`
			CNew  int  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &in) == nil && in.Usage != nil && in.Usage.I != nil && in.Usage.O != nil {
		return Usage{Known: true, Prompt: *in.Usage.I + in.Usage.CRead + in.Usage.CNew, Completion: *in.Usage.O, CacheRead: in.Usage.CRead, CacheWrite: in.Usage.CNew}
	}
	return Usage{}
}

// ValidateJSONText checks that text is one JSON value that satisfies schema (or, with a nil schema, a JSON object).
func ValidateJSONText(schema json.RawMessage, text string) error {
	var inst any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &inst); err != nil { // rejects any trailing text, even a stray closer
		return fmt.Errorf("the answer is not a single JSON value")
	}
	if schema == nil {
		if _, ok := inst.(map[string]any); !ok {
			return fmt.Errorf("the answer is not a JSON object")
		}
		return nil
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(schema, &s); err != nil {
		return fmt.Errorf("the requested schema is not a valid JSON Schema")
	}
	rs, err := s.Resolve(&jsonschema.ResolveOptions{})
	if err != nil {
		return fmt.Errorf("the requested schema cannot be resolved")
	}
	if err := rs.Validate(inst); err != nil {
		return fmt.Errorf("the answer does not satisfy the requested schema")
	}
	return nil
}

// ErrStructured is returned when a translated answer does not meet the structured-output request.
var ErrStructured = fmt.Errorf("provider answer violates the requested structured output")

// Finish turns a provider answer into the caller's protocol and reports its usage. A same-protocol answer is returned
// untouched (native quirks such as tagged or fenced JSON are the caller's to handle).
func Finish(callerProto string, t Target, p Prepared, answer []byte, requested string, now time.Time) ([]byte, Usage, error) {
	if !p.Translated {
		return answer, usageOnly(t.Provider.Kind, answer), nil
	}
	var r Reply
	var err error
	if t.Provider.Kind == "openai" {
		r, err = ParseOpenAIReply(answer)
	} else {
		r, err = ParseAnthropicReply(answer)
	}
	if err != nil {
		return nil, Usage{}, err
	}
	if p.Schema != nil || p.BestEffortJSON {
		if len(r.Blocks) == 0 || r.Stop == "length" || ValidateJSONText(p.Schema, r.Text()) != nil {
			return nil, r.Usage, ErrStructured
		}
	}
	var out []byte
	if callerProto == "openai" {
		out, err = r.ToOpenAI(requested, now)
	} else {
		out, err = r.ToAnthropic(requested)
	}
	return out, r.Usage, err
}
