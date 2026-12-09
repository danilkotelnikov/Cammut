package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"cammut/internal/llm"
	"cammut/internal/store"
	"cammut/internal/vault"
)

const llmUsage = `usage: cammut llm <command> [-db PATH] [-key FILE]
  presets
  provider list | add -id ID [-preset P] [-kind openai|anthropic] [-url URL] [-secret NAME | -no-key] [-private] [-rpm N] [-concurrency N]
           | rm -id ID | discover -id ID | set -id ID [-enabled true|false] [-rpm N] [-concurrency N] [-label L]
  model    list [-provider P] | add -provider P -id M [-in USD -out USD] [-enable] | enable|disable -provider P -id M | price -provider P -id M [-in USD -out USD]
  role     list | set -role R -chain p/m,p/m [-max-concurrent N] [-rpm N] [-budget USD] [-default-max-tokens N] [-max-output-tokens N] [-replay] [-force] | rm -role R
  test     -provider P -model M | -role R
  qualify  -provider P -model M [-long-chars N] [-only cap,cap]
  usage    [-days N] [-role R]
Prices are US dollars per million tokens; leave both out for "unknown". The key is typed at a hidden prompt: there is no -key-value flag.`

// llmEnv is what every llm subcommand needs: the database, the vault and a client.
type llmEnv struct {
	st  *store.Store
	v   *vault.Vault
	reg *llm.Registry
	cl  *llm.Client
}

func openLLM(dbPath, keyPath string) (*llmEnv, error) {
	key, err := vault.LoadKey(keyPath)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, err
	}
	v, err := vault.New(key, st)
	if err != nil {
		st.Close()
		return nil, err
	}
	reg := llm.NewRegistry(st.DB())
	if err := reg.Seed(context.Background()); err != nil {
		st.Close()
		return nil, err
	}
	if _, err := st.BackfillSecretPolicies(); err != nil {
		st.Close()
		return nil, err
	}
	cl, err := llm.NewClient(llm.Options{Registry: reg, SecretFor: vaultSecretFor(v), NoRecover: true})
	if err != nil {
		st.Close()
		return nil, err
	}
	return &llmEnv{st: st, v: v, reg: reg, cl: cl}, nil
}

func usd(micro int64) string { return strconv.FormatFloat(float64(micro)/1e6, 'f', -1, 64) }

func microOf(f float64) (int64, error) {
	if math.IsNaN(f) || f < 0 || f > 100000 {
		return 0, errors.New("prices are dollars per million tokens, 0 to 100000")
	}
	return int64(math.Round(f * 1e6)), nil
}

func priceText(m llm.Model) string {
	if !m.PriceKnown {
		return "unknown"
	}
	return usd(m.PriceInMicro) + "/" + usd(m.PriceOutMicro)
}

func llmCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(llmUsage)
	}
	group, rest := args[0], args[1:]
	if group == "presets" {
		for _, p := range llm.Presets() {
			fmt.Fprintf(out, "%-22s %-9s %s\n    %s\n", p.ID, p.Kind, p.BaseURL, p.Notes)
		}
		return nil
	}
	sub := ""
	if group != "test" && group != "qualify" && group != "usage" {
		if len(rest) == 0 {
			return errors.New(llmUsage)
		}
		sub, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet("llm "+group+" "+sub, flag.ContinueOnError)
	db := fs.String("db", defaultDB(), "sqlite path")
	keyPath := fs.String("key", defaultKeyPath(), "vault key file")
	id := fs.String("id", "", "provider or model id")
	preset := fs.String("preset", "", "provider preset")
	kind := fs.String("kind", "", "openai | anthropic")
	url := fs.String("url", "", "provider base URL")
	secret := fs.String("secret", "", "secret name holding the provider key")
	noKey := fs.Bool("no-key", false, "the endpoint needs no key")
	private := fs.Bool("private", false, "allow a private address (loopback, LAN, docker network)")
	rpm := fs.Int("rpm", -1, "requests per minute")
	conc := fs.Int("concurrency", -1, "requests in flight")
	label := fs.String("label", "", "label")
	enabled := fs.String("enabled", "", "true | false")
	provider := fs.String("provider", "", "provider id")
	modelID := fs.String("model", "", "model id")
	ctxTok := fs.Int("context", -1, "context window in tokens")
	inPrice := fs.Float64("in", -1, "price in USD per million input tokens")
	outPrice := fs.Float64("out", -1, "price in USD per million output tokens")
	enable := fs.Bool("enable", false, "enable the model")
	role := fs.String("role", "", "role name")
	chain := fs.String("chain", "", "comma-separated provider/model list, first = primary")
	maxConc := fs.Int("max-concurrent", -1, "role: calls in flight")
	budget := fs.Float64("budget", -1, "role: daily budget in USD (0 = no cap)")
	defMax := fs.Int("default-max-tokens", -1, "role: output tokens when the caller names none")
	maxOut := fs.Int("max-output-tokens", -1, "role: hard ceiling on output tokens")
	replay := fs.Bool("replay", false, "role: replay requests that were sent but never answered (off by default)")
	force := fs.Bool("force", false, "role: accept models that have not passed qualification")
	longChars := fs.Int("long-chars", 0, "qualify: size of the long-context probe in characters")
	only := fs.String("only", "", "qualify: comma-separated capabilities")
	days := fs.Int("days", 7, "usage: days")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	e, err := openLLM(*db, *keyPath)
	if err != nil {
		return err
	}
	defer e.st.Close()
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	switch group + " " + sub {
	case "provider list":
		ps, _ := e.reg.Providers()
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tKIND\tHOST\tENABLED\tRPM\tCONC\tKEY\tMODELS")
		for _, p := range ps {
			keyState := "none needed"
			if p.SecretName != "" {
				keyState = "missing"
				if pol, ok := e.v.Policy(p.SecretName); ok {
					keyState = "stored"
					if pol.Purpose != vault.PurposeLLMKey || !hasString(pol.Hosts, p.Host()) {
						keyState = "stored, NOT allowed for this host"
					}
				}
			}
			ms, _ := e.reg.Models(p.ID)
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%d\t%d\t%s\t%d\n", p.ID, p.Kind, p.Host(), p.Enabled, p.RPM, p.MaxConcurrent, keyState, len(ms))
		}
		return tw.Flush()
	case "provider add":
		return providerAdd(out, e, providerAddArgs{id: *id, preset: *preset, kind: *kind, url: *url, secret: *secret, set: set, noKey: *noKey, private: *private, rpm: *rpm, conc: *conc, label: *label})
	case "provider rm":
		if err := e.reg.DeleteProvider(*id); err != nil {
			return err
		}
		fmt.Fprintf(out, "removed %s (its stored key stays in the vault: delete it with `cammut admin secret delete` if you no longer need it)\n", *id)
	case "provider discover":
		r := e.cl.Discover(ctx, *id)
		if r.Error != "" {
			return errors.New(r.Error)
		}
		fmt.Fprintf(out, "found %d, added %d as disabled models with unknown prices, skipped %d unusable ids%s\n", r.Found, r.Added, r.Skipped, map[bool]string{true: " (list truncated)", false: ""}[r.Truncated])
	case "provider set":
		p, err := e.reg.Provider(*id)
		if err != nil {
			return err
		}
		if set["enabled"] {
			p.Enabled = *enabled == "true"
		}
		if set["rpm"] {
			p.RPM = *rpm
		}
		if set["concurrency"] {
			p.MaxConcurrent = *conc
		}
		if set["label"] {
			p.Label = *label
		}
		if err := e.reg.PutProvider(p); err != nil {
			return err
		}
		fmt.Fprintf(out, "updated %s\n", *id)
	case "model list":
		ms, _ := e.reg.Models(*provider)
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "MODEL\tENABLED\tPRICE (USD/M in/out)\tCONTEXT\tPASSED")
		for _, m := range ms {
			qs, _ := e.reg.Quals(m.ProviderID, m.ModelID)
			var pass []string
			for _, q := range qs {
				if q.Pass {
					pass = append(pass, q.Capability)
				}
			}
			fmt.Fprintf(tw, "%s/%s\t%v\t%s\t%d\t%s\n", m.ProviderID, m.ModelID, m.Enabled, priceText(m), m.Context, strings.Join(pass, ","))
		}
		return tw.Flush()
	case "model add", "model price":
		m := llm.Model{ProviderID: *provider, ModelID: *id, Enabled: *enable, Available: true, Source: "manual"}
		if sub == "price" {
			var err error
			if m, err = e.reg.Model(*provider, *id); err != nil {
				return err
			}
		} else if _, err := e.reg.Provider(*provider); err != nil {
			return err
		}
		if set["label"] {
			m.Label = *label
		}
		if set["context"] {
			m.Context = *ctxTok
		}
		if set["in"] != set["out"] {
			return errors.New("give both -in and -out, or neither for an unknown price (0 means free)")
		}
		if set["in"] {
			pin, err := microOf(*inPrice)
			if err != nil {
				return err
			}
			pout, err := microOf(*outPrice)
			if err != nil {
				return err
			}
			m.PriceKnown, m.PriceInMicro, m.PriceOutMicro = true, pin, pout
		} else if sub == "price" {
			m.PriceKnown, m.PriceInMicro, m.PriceOutMicro = false, 0, 0
		}
		if err := e.reg.PutModel(m); err != nil {
			return err
		}
		fmt.Fprintf(out, "saved %s/%s price %s\n", m.ProviderID, m.ModelID, priceText(m))
	case "model enable", "model disable":
		if err := e.reg.SetModelEnabled(*provider, *id, sub == "enable"); err != nil {
			return err
		}
		fmt.Fprintf(out, "%sd %s/%s\n", sub, *provider, *id)
	case "role list":
		rs, _ := e.reg.Roles()
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ROLE\tCHAIN\tCONC\tRPM\tBUDGET/DAY\tMAX OUT\tREPLAY")
		for _, r := range rs {
			var c []string
			for _, ref := range r.Chain {
				c = append(c, ref.Provider+"/"+ref.Model)
			}
			b := "no cap"
			if r.DailyBudgetMicro > 0 {
				b = "$" + usd(r.DailyBudgetMicro)
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%d\t%v\n", r.Role, strings.Join(c, ","), r.MaxConcurrent, r.RPM, b, r.MaxOutputTokens, r.Replay)
		}
		return tw.Flush()
	case "role set":
		return roleSet(out, e, *role, *chain, set, *maxConc, *rpm, *budget, *defMax, *maxOut, *replay, *force)
	case "role rm":
		if err := e.reg.DeleteRole(*role); err != nil {
			return err
		}
		fmt.Fprintf(out, "removed role %s\n", *role)
	default:
		switch group {
		case "test":
			return llmTest(ctx, out, e, *provider, *modelID, *role)
		case "qualify":
			return llmQualify(ctx, out, e, *provider, *modelID, *longChars, *only)
		case "usage":
			return llmUsageCmd(out, e, *days, *role)
		}
		return errors.New(llmUsage)
	}
	return nil
}

func hasString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

type providerAddArgs struct {
	id, preset, kind, url, secret, label string
	set                                  map[string]bool
	noKey, private                       bool
	rpm, conc                            int
}

func providerAdd(out io.Writer, e *llmEnv, a providerAddArgs) error {
	p := llm.Provider{ID: a.id, Label: a.label, Kind: a.kind, Preset: a.preset, BaseURL: a.url, Enabled: true, AllowPrivate: a.private, RPM: 30, MaxConcurrent: 2}
	if a.preset != "" {
		pr, ok := llm.PresetByID(a.preset)
		if !ok {
			return fmt.Errorf("unknown preset %q (see `cammut llm presets`)", a.preset)
		}
		if p.Kind == "" {
			p.Kind = pr.Kind
		}
		if p.BaseURL == "" {
			p.BaseURL = pr.BaseURL
		}
		p.RPM, p.MaxConcurrent, p.Profile = pr.RPM, pr.MaxConcurrent, pr.Profile
		if a.secret == "" && pr.SecretName != "" && a.id == pr.ID {
			a.secret = pr.SecretName
		}
	}
	if a.set["rpm"] {
		p.RPM = a.rpm
	}
	if a.set["concurrency"] {
		p.MaxConcurrent = a.conc
	}
	if p.Label == "" {
		p.Label = p.ID
	}
	switch {
	case a.noKey:
		p.SecretName = ""
	case a.secret != "":
		p.SecretName = a.secret
	default:
		p.SecretName = strings.ToUpper(strings.ReplaceAll(p.ID, "-", "_")) + "_API_KEY"
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if _, err := e.reg.Provider(p.ID); err == nil {
		return fmt.Errorf("provider %q exists", p.ID)
	}
	host := p.Host()
	if p.SecretName != "" {
		pol := vault.Policy{Purpose: vault.PurposeLLMKey, Hosts: []string{host}}
		old, exists := e.v.Policy(p.SecretName)
		if exists && (old.Purpose != pol.Purpose || len(old.Hosts) != 1 || old.Hosts[0] != host) {
			return fmt.Errorf("secret %s already exists with another purpose or host list: change it with `cammut admin secret policy` or pick another -secret", p.SecretName)
		}
		fmt.Fprintf(out, "The key for %s will be sent only to the host %s.\n", p.ID, host)
		typed, err := readLine("Type that host to confirm: ")
		if err != nil {
			return err
		}
		if typed != host {
			return errors.New("the typed host does not match: nothing was saved")
		}
		if !exists {
			key, err := readPassword("Key for " + p.ID + " (input hidden): ")
			if err != nil {
				return err
			}
			if err := e.v.PutWithPolicy(p.SecretName, key, pol); err != nil {
				return err
			}
			fmt.Fprintf(out, "stored %s in the vault (purpose llm-provider-key, host %s)\n", p.SecretName, host)
		} else {
			fmt.Fprintf(out, "kept the key already stored as %s\n", p.SecretName)
		}
	}
	if err := e.reg.PutProvider(p); err != nil {
		return err
	}
	fmt.Fprintf(out, "provider %s saved: %s, %d requests per minute, %d at a time (change with `llm provider set`). Next: `llm provider discover -id %s` or `llm model add`, then `llm test` and `llm qualify`.\n", p.ID, host, p.RPM, p.MaxConcurrent, p.ID)
	return nil
}

func roleSet(out io.Writer, e *llmEnv, name, chain string, set map[string]bool, maxConc, rpm int, budget float64, defMax, maxOut int, replay, force bool) error {
	ro, err := e.reg.Role(name)
	if err != nil {
		if !errors.Is(err, llm.ErrNotFound) {
			return err
		}
		ro = llm.Role{Role: name, MaxConcurrent: 1, RPM: 30, DefaultMaxTokens: 2048, MaxOutputTokens: 8192}
	}
	if set["chain"] {
		ro.Chain = nil
		for _, s := range strings.Split(chain, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			prov, model, ok := strings.Cut(s, "/")
			if !ok || prov == "" || model == "" {
				return fmt.Errorf("chain entry %q: write provider/model", s)
			}
			ro.Chain = append(ro.Chain, llm.Ref{Provider: prov, Model: model})
		}
	}
	if set["max-concurrent"] {
		ro.MaxConcurrent = maxConc
	}
	if set["rpm"] {
		ro.RPM = rpm
	}
	if set["budget"] {
		m, err := microOf(budget)
		if err != nil {
			return err
		}
		ro.DailyBudgetMicro = m
	}
	if set["default-max-tokens"] {
		ro.DefaultMaxTokens = defMax
	}
	if set["max-output-tokens"] {
		ro.MaxOutputTokens = maxOut
	}
	if set["replay"] {
		ro.Replay = replay
	}
	if !force {
		if err := e.reg.QualificationGate(name, ro.Chain); err != nil {
			return err
		}
	}
	if err := e.reg.PutRole(ro); err != nil {
		return err
	}
	var c []string
	for _, ref := range ro.Chain {
		c = append(c, ref.Provider+"/"+ref.Model)
	}
	fmt.Fprintf(out, "role %s: %s (takes effect at once, no restart)\n", name, strings.Join(c, " -> "))
	return nil
}

func llmTest(ctx context.Context, out io.Writer, e *llmEnv, provider, model, role string) error {
	if role != "" {
		res, err := e.cl.Do(ctx, llm.Call{Spec: "role:" + role, Proto: "openai", Caller: "cli-test", Body: []byte(`{"model":"x","messages":[{"role":"user","content":"Reply with the single word pong."}],"max_tokens":64}`)})
		if err != nil {
			return errors.New(llm.FailureText(err))
		}
		res.Body.Close()
		fmt.Fprintf(out, "ok role:%s served by %s/%s\n", role, res.Target.Provider.ID, res.Target.Model.ModelID)
		return nil
	}
	p, err := e.reg.Provider(provider)
	if err != nil {
		return err
	}
	m, err := e.reg.Model(provider, model)
	if err != nil {
		return err
	}
	r := e.cl.TestTarget(ctx, llm.Target{Provider: p, Model: m})
	if !r.OK {
		return errors.New(r.Error)
	}
	tok := "tokens unknown"
	if r.TokensIn != nil {
		tok = fmt.Sprintf("tokens=%d+%d", *r.TokensIn, *r.TokensOut)
	}
	fmt.Fprintf(out, "ok %dms %s/%s %s\n", r.MS, provider, model, tok)
	return nil
}

func llmQualify(ctx context.Context, out io.Writer, e *llmEnv, provider, model string, longChars int, only string) error {
	p, err := e.reg.Provider(provider)
	if err != nil {
		return err
	}
	m, err := e.reg.Model(provider, model)
	if err != nil {
		return err
	}
	opt := llm.QualifyOptions{LongChars: longChars}
	for _, o := range strings.Split(only, ",") {
		if o = strings.TrimSpace(o); o != "" {
			opt.Only = append(opt.Only, o)
		}
	}
	fmt.Fprintf(out, "Qualifying %s/%s with fixed synthetic prompts (nothing you wrote is sent; prompts and answers are not stored).\n", provider, model)
	e.cl.Qualify(ctx, llm.Target{Provider: p, Model: m}, opt, func(r llm.QualResult) {
		mark := "FAIL"
		if r.Pass {
			mark = "PASS"
		}
		fmt.Fprintf(out, "%s  %-18s %6dms  %s\n", mark, r.Capability, r.MS, r.Detail)
	})
	qs, _ := e.reg.Quals(provider, model)
	var names []string
	for role := range llm.RoleNeeds {
		if len(llm.Missing(role, qs)) == 0 {
			names = append(names, role)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		fmt.Fprintln(out, "This model does not qualify for any Hindsight role yet.")
	} else {
		fmt.Fprintf(out, "Qualifies for: %s\n", strings.Join(names, ", "))
	}
	return nil
}

func llmUsageCmd(out io.Writer, e *llmEnv, days int, role string) error {
	totals, err := e.reg.UsageSummary(time.Now().AddDate(0, 0, -days))
	if err != nil {
		return err
	}
	var roles []string
	for r := range totals {
		if role == "" || r == role {
			roles = append(roles, r)
		}
	}
	sort.Strings(roles)
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ROLE\tCALLS\tOK\tTOKENS IN\tTOKENS OUT\tNO USAGE REPORTED\tCOST (USD, priced calls only)")
	for _, r := range roles {
		t := totals[r]
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%s\n", r, t.Calls, t.OK, t.TokensIn, t.TokensOut, t.Unknown, usd(t.CostMicro))
	}
	return tw.Flush()
}
