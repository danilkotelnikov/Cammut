// Package arxloit provides safe, read-only Core lookups (Luhn/BIN resolution with mandatory 6+4 PAN masking,
// ITU-T E.164 national numbering plan validation, and defensive IOC extraction with R007 secret redaction).
package arxloit

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
)

//go:embed data/dialplans.json.gz
var dialPlansGZ []byte

//go:embed data/bin.tsv.gz
var binTSVGZ []byte

var ErrBadInput = errors.New("bad input")

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadInput, fmt.Sprintf(format, a...))
}

type DialPlan struct {
	ISO      string   `json:"iso"`
	Name     string   `json:"name"`
	Dial     string   `json:"dial"`
	Trunk    string   `json:"trunk"`
	MinNSN   int      `json:"minNsn"`
	MaxNSN   int      `json:"maxNsn"`
	Prefixes []string `json:"prefixes"`
	TimeZone string   `json:"timeZone"`
	Locale   string   `json:"locale"`
	MCC      string   `json:"mcc"`
}

type BinRecord struct {
	BIN      string `json:"bin"`
	Brand    string `json:"brand"`
	Kind     string `json:"kind"`
	Bank     string `json:"bank"`
	Country  string `json:"country"`
	Currency string `json:"currency"`
}

type Stats struct {
	DialPlansCount  int    `json:"dialplans_count"`
	BinsCount       int    `json:"bins_count"`
	DialPlansSHA256 string `json:"dialplans_sha256"`
	BinsSHA256      string `json:"bins_sha256"`
}

type Service struct {
	plans      []DialPlan
	plansByISO map[string]DialPlan
	bins       []BinRecord
	binsByPref map[string]BinRecord
	maxBinLen  int
	stats      Stats
}

var (
	defaultOnce sync.Once
	defaultSvc  *Service
	defaultErr  error
)

func Default() (*Service, error) {
	defaultOnce.Do(func() {
		defaultSvc, defaultErr = loadEmbedded()
	})
	return defaultSvc, defaultErr
}

func gunzip(raw []byte) ([]byte, string, error) {
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	defer gr.Close()
	out, err := io.ReadAll(io.LimitReader(gr, 16<<20))
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(out)
	return out, hex.EncodeToString(sum[:]), nil
}

func loadEmbedded() (*Service, error) {
	dpBytes, dpHash, err := gunzip(dialPlansGZ)
	if err != nil {
		return nil, fmt.Errorf("gunzip dialplans: %w", err)
	}
	var plans []DialPlan
	if err := json.Unmarshal(dpBytes, &plans); err != nil {
		return nil, fmt.Errorf("parse dialplans: %w", err)
	}
	// Sort longest dial code first so +1684 matches before +1.
	sort.Slice(plans, func(i, j int) bool {
		if len(plans[i].Dial) != len(plans[j].Dial) {
			return len(plans[i].Dial) > len(plans[j].Dial)
		}
		return plans[i].ISO < plans[j].ISO
	})
	byISO := make(map[string]DialPlan, len(plans))
	for _, p := range plans {
		byISO[strings.ToUpper(p.ISO)] = p
	}

	binBytes, binHash, err := gunzip(binTSVGZ)
	if err != nil {
		return nil, fmt.Errorf("gunzip bins: %w", err)
	}
	lines := strings.Split(string(binBytes), "\n")
	bins := make([]BinRecord, 0, len(lines))
	byPref := make(map[string]BinRecord, len(lines))
	maxLen := 6
	for _, ln := range lines {
		ln = strings.TrimRight(ln, "\r")
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		parts := strings.Split(ln, "\t")
		if len(parts) < 5 {
			continue
		}
		b := strings.TrimSpace(parts[0])
		if len(b) < 4 || !allDigits(b) {
			continue
		}
		brand := strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(parts[1], `"`, "")))
		if brand == "AMEX" {
			brand = "AMERICAN EXPRESS"
		}
		cur := ""
		if len(parts) > 5 {
			cur = strings.TrimSpace(parts[5])
		}
		rec := BinRecord{
			BIN:      b,
			Brand:    brand,
			Kind:     strings.TrimSpace(parts[2]),
			Bank:     strings.TrimSpace(parts[3]),
			Country:  strings.TrimSpace(parts[4]),
			Currency: cur,
		}
		bins = append(bins, rec)
		byPref[b] = rec
		if len(b) > maxLen && len(b) <= 8 {
			maxLen = len(b)
		}
	}
	return &Service{
		plans:      plans,
		plansByISO: byISO,
		bins:       bins,
		binsByPref: byPref,
		maxBinLen:  maxLen,
		stats: Stats{
			DialPlansCount:  len(plans),
			BinsCount:       len(bins),
			DialPlansSHA256: dpHash,
			BinsSHA256:      binHash,
		},
	}, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func digitsOnly(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// LuhnValid checks the ISO/IEC 7812-1 Luhn checksum on a 12-to-19-digit string.
func LuhnValid(digits string) bool {
	if len(digits) < 12 || len(digits) > 19 || !allDigits(digits) {
		return false
	}
	sum := 0
	dbl := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if dbl {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		dbl = !dbl
	}
	return sum%10 == 0
}

// MaskPAN masks digits beyond the first 6 and last 4 so raw PANs never leave memory.
func MaskPAN(digits string) string {
	if len(digits) <= 10 {
		return digits
	}
	mid := len(digits) - 10
	return digits[:6] + strings.Repeat("*", mid) + digits[len(digits)-4:]
}

var (
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`),
		regexp.MustCompile(`\bghp_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{16,}\b`),
		regexp.MustCompile(`\bcmt_[0-9a-fA-F]{24,}\b`),
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]{12,}\b`),
		regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`),
	}
	panCandidateRe = regexp.MustCompile(`\b(?:\d[ -]?){11,18}\d\b`)
)

// RedactAndMask scrubs R007 secrets and masks any 12-to-19-digit sequences fail-closed.
func RedactAndMask(s string) (clean string, secretsRedacted int, pansMasked int) {
	out := s
	for _, re := range secretPatterns {
		out = re.ReplaceAllStringFunc(out, func(_ string) string {
			secretsRedacted++
			return "[REDACTED:R007]"
		})
	}
	out = panCandidateRe.ReplaceAllStringFunc(out, func(m string) string {
		d := digitsOnly(m)
		if len(d) >= 12 && len(d) <= 19 {
			pansMasked++
			return MaskPAN(d)
		}
		return m
	})
	return out, secretsRedacted, pansMasked
}

func (s *Service) Stats() Stats { return s.stats }

func (s *Service) ResolveBIN(digits string) (BinRecord, bool) {
	top := s.maxBinLen
	if len(digits) < top {
		top = len(digits)
	}
	for l := top; l >= 4; l-- {
		if rec, ok := s.binsByPref[digits[:l]]; ok {
			return rec, true
		}
	}
	return BinRecord{}, false
}

type LookupResult struct {
	Kind       string     `json:"kind"` // country | card | msisdn | bin | unknown
	Masked     string     `json:"masked,omitempty"`
	LuhnValid  *bool      `json:"luhn_valid,omitempty"`
	E164       string     `json:"e164,omitempty"`
	National   string     `json:"national,omitempty"`
	ISO        string     `json:"iso,omitempty"`
	Country    string     `json:"country,omitempty"`
	Dial       string     `json:"dial,omitempty"`
	MCC        string     `json:"mcc,omitempty"`
	TimeZone   string     `json:"timezone,omitempty"`
	Locale     string     `json:"locale,omitempty"`
	BINRecord  *BinRecord `json:"bin_record,omitempty"`
	DialPlan   *DialPlan  `json:"dial_plan,omitempty"`
	Sanitized  string     `json:"input,omitempty"`
	Provenance string     `json:"source"`
}

// Lookup resolves a country ISO/name, masked PAN/BIN, or E.164 MSISDN safely.
func (s *Service) Lookup(raw string) (LookupResult, error) {
	in := strings.TrimSpace(raw)
	if in == "" {
		return LookupResult{}, bad("query is required")
	}
	if len(in) > 256 {
		return LookupResult{}, bad("query exceeds 256 characters")
	}
	if len(in) <= 3 && isAlpha(in) {
		if p, ok := s.plansByISO[strings.ToUpper(in)]; ok {
			cp := p
			return LookupResult{
				Kind:       "country",
				ISO:        p.ISO,
				Country:    p.Name,
				Dial:       "+" + p.Dial,
				MCC:        p.MCC,
				TimeZone:   p.TimeZone,
				Locale:     p.Locale,
				DialPlan:   &cp,
				Provenance: "ArXloit.Core DialPlans",
			}, nil
		}
	}
	for _, p := range s.plans {
		if strings.EqualFold(p.Name, in) {
			cp := p
			return LookupResult{
				Kind:       "country",
				ISO:        p.ISO,
				Country:    p.Name,
				Dial:       "+" + p.Dial,
				MCC:        p.MCC,
				TimeZone:   p.TimeZone,
				Locale:     p.Locale,
				DialPlan:   &cp,
				Provenance: "ArXloit.Core DialPlans",
			}, nil
		}
	}

	digits := digitsOnly(in)
	ExplicitPlus := strings.HasPrefix(in, "+")

	// Card / PAN check when not explicitly E.164 '+' prefixed and 12..19 digits.
	if !ExplicitPlus && len(digits) >= 12 && len(digits) <= 19 {
		lv := LuhnValid(digits)
		rec, hasBin := s.ResolveBIN(digits)
		if lv && hasBin {
			cp := rec
			return LookupResult{
				Kind:       "card",
				Masked:     MaskPAN(digits),
				LuhnValid:  &lv,
				BINRecord:  &cp,
				Country:    rec.Country,
				Provenance: "ArXloit.Core bin.tsv",
			}, nil
		}
	}

	// MSISDN E.164 check across sorted DialPlans.
	if len(digits) >= 7 && len(digits) <= 15 {
		for _, p := range s.plans {
			if !strings.HasPrefix(digits, p.Dial) {
				continue
			}
			nsn := digits[len(p.Dial):]
			if p.Trunk != "" && strings.HasPrefix(nsn, p.Trunk) {
				nsn = nsn[len(p.Trunk):]
			}
			if len(nsn) < p.MinNSN || len(nsn) > p.MaxNSN {
				continue
			}
			prefOK := len(p.Prefixes) == 0
			for _, pr := range p.Prefixes {
				if strings.HasPrefix(nsn, pr) {
					prefOK = true
					break
				}
			}
			if prefOK {
				return LookupResult{
					Kind:       "msisdn",
					E164:       "+" + p.Dial + nsn,
					National:   nsn,
					ISO:        p.ISO,
					Country:    p.Name,
					Dial:       "+" + p.Dial,
					MCC:        p.MCC,
					TimeZone:   p.TimeZone,
					Locale:     p.Locale,
					Provenance: "ArXloit.Core DialPlans",
				}, nil
			}
		}
	}

	// Bare 4..8 digit BIN prefix lookup.
	if !ExplicitPlus && len(digits) >= 4 && len(digits) <= 8 && len(digits) == len(in) {
		if rec, ok := s.ResolveBIN(digits); ok {
			cp := rec
			return LookupResult{
				Kind:       "bin",
				BINRecord:  &cp,
				Country:    rec.Country,
				Provenance: "ArXloit.Core bin.tsv",
			}, nil
		}
	}

	// Fail-closed: if 12..19 digits failed Luhn or MSISDN, still mask before returning!
	if len(digits) >= 12 && len(digits) <= 19 {
		lv := LuhnValid(digits)
		var bp *BinRecord
		if rec, ok := s.ResolveBIN(digits); ok {
			cp := rec
			bp = &cp
		}
		return LookupResult{
			Kind:       "card",
			Masked:     MaskPAN(digits),
			LuhnValid:  &lv,
			BINRecord:  bp,
			Provenance: "ArXloit.Core Luhn/BIN verifier",
		}, nil
	}

	clean, _, _ := RedactAndMask(in)
	return LookupResult{Kind: "unknown", Sanitized: clean, Provenance: "ArXloit.Core"}, nil
}

func isAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return s != ""
}

type BinQuery struct {
	Prefix  string
	Brand   string
	Bank    string
	Country string
	Limit   int
}

func (s *Service) SearchBINs(q BinQuery) ([]BinRecord, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	pref := digitsOnly(q.Prefix)
	brand := strings.ToUpper(strings.TrimSpace(q.Brand))
	bank := strings.ToUpper(strings.TrimSpace(q.Bank))
	country := strings.ToUpper(strings.TrimSpace(q.Country))
	if pref == "" && brand == "" && bank == "" && country == "" {
		return nil, bad("at least one filter (prefix, brand, bank, or country) is required")
	}
	out := make([]BinRecord, 0, limit)
	for _, r := range s.bins {
		if pref != "" && !strings.HasPrefix(r.BIN, pref) {
			continue
		}
		if brand != "" && !strings.Contains(r.Brand, brand) {
			continue
		}
		if bank != "" && !strings.Contains(strings.ToUpper(r.Bank), bank) {
			continue
		}
		if country != "" && !strings.EqualFold(r.Country, country) {
			continue
		}
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *Service) QueryDialPlans(q string) ([]DialPlan, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		if len(s.plans) > 25 {
			return append([]DialPlan(nil), s.plans[:25]...), nil
		}
		return append([]DialPlan(nil), s.plans...), nil
	}
	low := strings.ToLower(q)
	dig := strings.TrimPrefix(q, "+")
	var out []DialPlan
	for _, p := range s.plans {
		if strings.EqualFold(p.ISO, q) || strings.Contains(strings.ToLower(p.Name), low) || p.Dial == dig || p.MCC == q {
			out = append(out, p)
		}
	}
	return out, nil
}

type IOCReport struct {
	IPv4            []string `json:"ipv4"`
	IPv6            []string `json:"ipv6"`
	URLsDefanged    []string `json:"urls_defanged"`
	SHA256          []string `json:"sha256"`
	SHA1            []string `json:"sha1"`
	MD5             []string `json:"md5"`
	CVEs            []string `json:"cves"`
	SecretsRedacted int      `json:"secrets_redacted"`
	PANsMasked      int      `json:"pans_masked"`
	RedactedPreview string   `json:"redacted_preview"`
}

var (
	urlRe    = regexp.MustCompile(`https?://[^\s"'<>]+`)
	ipv4Re   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	sha256Re = regexp.MustCompile(`\b[a-fA-F0-9]{64}\b`)
	sha1Re   = regexp.MustCompile(`\b[a-fA-F0-9]{40}\b`)
	md5Re    = regexp.MustCompile(`\b[a-fA-F0-9]{32}\b`)
	cveRe    = regexp.MustCompile(`(?i)\bCVE-\d{4}-\d{4,7}\b`)
)

func defangURL(u string) string {
	u = strings.Replace(u, "https://", "hxxps://", 1)
	u = strings.Replace(u, "http://", "hxxp://", 1)
	return strings.ReplaceAll(u, ".", "[.]")
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	m := make(map[string]struct{}, len(in))
	for _, s := range in {
		if s != "" {
			m[s] = struct{}{}
		}
	}
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// ExtractIOCs extracts defensive indicators while scrubbing secrets and masking PANs fail-closed.
func ExtractIOCs(text string) (IOCReport, error) {
	if len(text) > 256<<10 {
		return IOCReport{}, bad("input text exceeds 256 KiB")
	}
	clean, secN, panN := RedactAndMask(text)

	var v4, v6 []string
	for _, cand := range ipv4Re.FindAllString(clean, 200) {
		if ip := net.ParseIP(cand); ip != nil && ip.To4() != nil {
			v4 = append(v4, ip.String())
		}
	}
	for _, tok := range strings.FieldsFunc(clean, func(r rune) bool {
		return !(r == ':' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'))
	}) {
		if strings.Count(tok, ":") >= 2 {
			if ip := net.ParseIP(tok); ip != nil && ip.To4() == nil {
				v6 = append(v6, ip.String())
			}
		}
	}

	var urls []string
	for _, u := range urlRe.FindAllString(clean, 200) {
		urls = append(urls, defangURL(strings.TrimRight(u, ".,;:)")))
	}

	s256 := uniqueSorted(toLowerSlice(sha256Re.FindAllString(clean, 200)))
	s256Set := map[string]bool{}
	for _, h := range s256 {
		s256Set[h] = true
	}
	var s1Raw []string
	for _, h := range sha1Re.FindAllString(clean, 200) {
		hl := strings.ToLower(h)
		sub := false
		for full := range s256Set {
			if strings.Contains(full, hl) {
				sub = true
				break
			}
		}
		if !sub {
			s1Raw = append(s1Raw, hl)
		}
	}
	s1 := uniqueSorted(s1Raw)
	var md5Raw []string
	for _, h := range md5Re.FindAllString(clean, 200) {
		hl := strings.ToLower(h)
		sub := false
		for full := range s256Set {
			if strings.Contains(full, hl) {
				sub = true
				break
			}
		}
		for _, full := range s1 {
			if strings.Contains(full, hl) {
				sub = true
				break
			}
		}
		if !sub {
			md5Raw = append(md5Raw, hl)
		}
	}

	var cves []string
	for _, c := range cveRe.FindAllString(clean, 200) {
		cves = append(cves, strings.ToUpper(c))
	}

	preview := clean
	if len([]rune(preview)) > 600 {
		preview = string([]rune(preview)[:600]) + "…"
	}
	return IOCReport{
		IPv4:            uniqueSorted(v4),
		IPv6:            uniqueSorted(v6),
		URLsDefanged:    uniqueSorted(urls),
		SHA256:          s256,
		SHA1:            s1,
		MD5:             uniqueSorted(md5Raw),
		CVEs:            uniqueSorted(cves),
		SecretsRedacted: secN,
		PANsMasked:      panN,
		RedactedPreview: preview,
	}, nil
}

func toLowerSlice(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}
