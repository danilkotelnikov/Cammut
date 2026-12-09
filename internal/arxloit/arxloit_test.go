package arxloit

import (
	"strings"
	"testing"
)

func TestArXloitCoreLookupAndFailClosedMasking(t *testing.T) {
	svc, err := Default()
	if err != nil {
		t.Fatalf("load embedded: %v", err)
	}
	st := svc.Stats()
	if st.DialPlansCount < 50 || st.BinsCount < 30000 {
		t.Fatalf("unexpected dataset counts: %+v", st)
	}

	// Country lookup
	cRes, err := svc.Lookup("AT")
	if err != nil || cRes.Kind != "country" || cRes.Dial != "+43" || cRes.MCC != "232" {
		t.Fatalf("country AT lookup: %+v err=%v", cRes, err)
	}

	// MSISDN E.164 normalization with trunk strip
	mRes, err := svc.Lookup("+43 0664 1234567")
	if err != nil || mRes.Kind != "msisdn" || mRes.E164 != "+436641234567" || mRes.ISO != "AT" {
		t.Fatalf("msisdn lookup: %+v err=%v", mRes, err)
	}

	// Valid Luhn card on real Amex BIN 340000 (15 digits: 340000000000009 -> check Luhn)
	// Build a valid 15-digit Luhn on 340000:
	pan := "34000012345678"
	for d := 0; d <= 9; d++ {
		cand := pan + string(rune('0'+d))
		if LuhnValid(cand) {
			pan = cand
			break
		}
	}
	cardRes, err := svc.Lookup(pan)
	if err != nil || cardRes.Kind != "card" || cardRes.LuhnValid == nil || !*cardRes.LuhnValid {
		t.Fatalf("valid card lookup: %+v err=%v", cardRes, err)
	}
	if strings.Contains(cardRes.Masked, pan[6:11]) || cardRes.Masked != "340000*****"+pan[len(pan)-4:] {
		t.Fatalf("raw PAN leaked or mis-masked: got %q for pan %q", cardRes.Masked, pan)
	}
	if cardRes.BINRecord == nil || cardRes.BINRecord.Brand != "AMERICAN EXPRESS" {
		t.Fatalf("expected AMERICAN EXPRESS BIN record: %+v", cardRes.BINRecord)
	}

	// Invalid Luhn 16-digit sequence MUST still be masked fail-closed!
	badPAN := "4111111111111112"
	badRes, err := svc.Lookup(badPAN)
	if err != nil || strings.Contains(badRes.Masked, "1111111111") || badRes.Sanitized != "" {
		t.Fatalf("invalid PAN was not masked fail-closed: %+v err=%v", badRes, err)
	}

	// IOC & R007 secret redaction
	rep, err := ExtractIOCs("Leak sk-proj1234567890abcdef and cmt_0123456789abcdef0123456789abcdef plus PAN " + pan + " at https://evil.example/a?x=1 IP 203.0.113.9 CVE-2026-12345")
	if err != nil {
		t.Fatalf("ExtractIOCs: %v", err)
	}
	if rep.SecretsRedacted < 2 || rep.PANsMasked < 1 {
		t.Fatalf("expected secret and PAN redaction: %+v", rep)
	}
	if strings.Contains(rep.RedactedPreview, "sk-proj") || strings.Contains(rep.RedactedPreview, "cmt_0123") || strings.Contains(rep.RedactedPreview, pan) {
		t.Fatalf("secret or PAN leaked into preview: %q", rep.RedactedPreview)
	}
	if len(rep.IPv4) != 1 || rep.IPv4[0] != "203.0.113.9" || len(rep.CVEs) != 1 || rep.CVEs[0] != "CVE-2026-12345" {
		t.Fatalf("unexpected IOCs: %+v", rep)
	}
}
