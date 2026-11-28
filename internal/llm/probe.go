package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Everything in this file talks to a provider with fixed synthetic prompts or a model-list request. No caller text
// reaches a provider here, and the text returned to a person is a fixed local sentence, never provider text: a
// provider can reflect the credential it was sent.

const (
	maxListBody   = 4 << 20
	maxListPages  = 5
	maxListModels = 2000
)

// DiscoverResult says what a model-list request found.
type DiscoverResult struct {
	Found     int    `json:"found"`
	Added     int    `json:"added"`
	Skipped   int    `json:"skipped"` // ids with a shape Cammut will not store
	Truncated bool   `json:"truncated"`
	Error     string `json:"error"`
}

// FailureText turns a failed call into a fixed sentence.
func FailureText(err error) string {
	var ce *CallError
	if !errors.As(err, &ce) {
		return "the request failed"
	}
	switch ce.Kind {
	case "unavailable":
		switch ce.Detail {
		case "no_key":
			return "no key is stored for this provider"
		case "secret_not_allowed":
			return "the stored key is not allowed to be sent to this provider's host (check the key's purpose and hosts)"
		case "rate_limited":
			return "the provider rate-limited the request (429)"
		case "server_error":
			return "the provider answered with a server error"
		case "dial":
			return "could not connect to the provider"
		case "provider_auth_or_model":
			return "the provider rejected the key or does not know the model"
		case "self_route":
			return "the base URL points at Cammut itself"
		case "bad_endpoint":
			return "the base URL is not usable"
		case "structured_invalid", "bad_answer":
			return "the provider's answer could not be read"
		}
		return "the provider could not serve the request"
	case "bad_request":
		if ce.Status >= 400 && ce.Status < 500 {
			return fmt.Sprintf("the provider rejected the request (status %d)", ce.Status)
		}
		return "the request was not valid"
	case "indeterminate":
		return "no complete answer within the time limit (the request had been sent)"
	case "busy":
		return "too many requests in flight for this provider"
	case "budget_exceeded":
		return "the daily budget is used up"
	case "accounting":
		return "spend accounting is unavailable"
	case "unsupported_cross_protocol":
		return "the test request cannot be carried to this provider"
	}
	return "the request failed"
}

func (c *Client) listURL(p Provider, after string) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if p.Kind == "anthropic" {
		root := base + "/v1/models"
		if strings.HasSuffix(base, "/v1") {
			root = base + "/models"
		}
		q := url.Values{"limit": {"1000"}}
		if after != "" {
			q.Set("after_id", after)
		}
		return root + "?" + q.Encode()
	}
	return base + "/models"
}

func cleanModelID(id string) string {
	return strings.TrimPrefix(id, "models/")
}

// Discover lists the models a provider says it serves and stores the new ones as DISABLED rows with unknown prices.
// The request carries the provider's key (for the provider's own host only, under the same purpose check as any call);
// pagination follows the cursor value only, never a URL from the answer; size, pages and count are bounded.
func (c *Client) Discover(ctx context.Context, providerID string) DiscoverResult {
	var out DiscoverResult
	p, err := c.reg.Provider(providerID)
	if err != nil {
		out.Error = "unknown provider"
		return out
	}
	if err := c.syncPolicy(false); err != nil {
		out.Error = "routing policy could not be applied"
		return out
	}
	key := ""
	if p.SecretName != "" {
		k, err := c.o.SecretFor(p.SecretName, "llm-provider-key", p.Host())
		if err != nil || k == "" {
			if errors.Is(err, ErrKeyNotAllowed) {
				out.Error = "the stored key is not allowed to be sent to this provider's host"
			} else {
				out.Error = "no key is stored for this provider"
			}
			return out
		}
		key = k
	}
	if o, err := p.Origin(); err != nil || (c.o.Self != nil && c.o.Self(o)) {
		out.Error = "the base URL is not usable"
		return out
	}
	_, _, pg, pw := c.limits("", Role{}, p)
	rel, err := pg.acquire(ctx, maxSlotWait, maxQueue)
	if err != nil {
		out.Error = "too many requests in flight for this provider"
		return out
	}
	defer rel()
	c.mu.Lock()
	g := c.guard
	c.mu.Unlock()
	seen := map[string]bool{}
	after := ""
	for page := 0; page < maxListPages; page++ {
		if err := pw.wait(ctx, maxSlotWait, c.o.Sleep); err != nil {
			out.Error = "too many requests in flight for this provider"
			return out
		}
		req, err := g.NewRequest(ctx, http.MethodGet, c.listURL(p, after), nil)
		if err != nil {
			out.Error = "the base URL is not usable"
			return out
		}
		if p.Kind == "anthropic" {
			req.Header.Set("anthropic-version", anthropicVersion)
			if key != "" {
				req.Header.Set("x-api-key", key)
			}
		} else if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := g.Client().Do(req)
		if err != nil {
			out.Error = "could not reach the provider"
			return out
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxListBody+1))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 401 || resp.StatusCode == 403:
			out.Error = "provider rejected the key"
			return out
		case resp.StatusCode == 404 || resp.StatusCode == 405:
			out.Error = "this provider has no model list route: add models by hand"
			return out
		case resp.StatusCode == 429:
			out.Error = "the provider rate-limited the request (429)"
			return out
		case resp.StatusCode != 200:
			out.Error = fmt.Sprintf("the provider answered with status %d", resp.StatusCode)
			return out
		case rerr != nil || len(raw) > maxListBody:
			out.Error = "the model list was cut off or too large"
			return out
		}
		var list struct {
			Data []struct {
				ID            string `json:"id"`
				ContextLength int    `json:"context_length"`
				ContextWindow int    `json:"context_window"`
				MaxInput      int    `json:"max_input_tokens"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(raw), &list); err != nil || list.Data == nil {
			out.Error = "the answer is not a model list"
			return out
		}
		for _, m := range list.Data {
			id := cleanModelID(m.ID)
			if !ValidModelID(id) {
				out.Skipped++
				continue
			}
			if seen[id] {
				continue
			}
			if len(seen) >= maxListModels {
				out.Truncated = true
				break
			}
			seen[id] = true
			ctxLen := m.ContextLength
			if ctxLen == 0 {
				ctxLen = m.ContextWindow
			}
			if ctxLen == 0 {
				ctxLen = m.MaxInput
			}
			if ctxLen < 0 || ctxLen > 1<<31-1 {
				ctxLen = 0
			}
			added, err := c.reg.AddDiscovered(p.ID, id, ctxLen)
			if err != nil {
				out.Error = "the model list could not be stored"
				return out
			}
			out.Found++
			if added {
				out.Added++
			}
		}
		if out.Truncated || !list.HasMore || list.LastID == "" || p.Kind != "anthropic" {
			break
		}
		after = list.LastID
	}
	return out
}

// TestResult is the outcome of one fixed test call.
type TestResult struct {
	OK        bool   `json:"ok"`
	MS        int64  `json:"ms"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	TokensIn  *int   `json:"tokens_in"`
	TokensOut *int   `json:"tokens_out"`
	Error     string `json:"error"`
}

// RunTarget runs one call against exactly one target, bypassing role chains (a model that is not yet enabled can be
// tested). Admission limits, key policy, accounting and the network guard all apply.
func (c *Client) RunTarget(ctx context.Context, t Target, call Call) (*Result, error) {
	return c.DoResolved(ctx, call, Resolved{Chain: []Target{t}})
}

func pingBody() []byte {
	return []byte(`{"model":"x","messages":[{"role":"user","content":"Reply with the single word pong."}],"max_tokens":64}`)
}

// TestTarget sends one tiny fixed request and reports the outcome in fixed words. It proves the key, the route and the
// policy, not that the model can extract facts or reflect: that is Qualify's job.
func (c *Client) TestTarget(ctx context.Context, t Target) TestResult {
	out := TestResult{Provider: t.Provider.ID, Model: t.Model.ModelID}
	started := time.Now()
	res, err := c.RunTarget(ctx, t, Call{Proto: "openai", Body: pingBody(), Caller: "console-test"})
	out.MS = time.Since(started).Milliseconds()
	if err != nil {
		out.Error = FailureText(err)
		return out
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	res.Body.Close()
	r, perr := ParseOpenAIReply(raw)
	if perr != nil {
		out.Error = "the provider's answer could not be read"
		return out
	}
	out.OK = true
	if r.Usage.Known {
		in, o := r.Usage.Prompt, r.Usage.Completion
		out.TokensIn, out.TokensOut = &in, &o
	}
	return out
}
