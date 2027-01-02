package gateway_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"cammut/internal/testutil/gwenv"
)

func TestSecurityTxtCarriesContactAndExpires(t *testing.T) {
	e := gwenv.New(t)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(e.URL() + "/.well-known/security.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	if resp.StatusCode != 200 || !strings.Contains(body, "Contact:") || !strings.Contains(body, "Expires:") {
		t.Fatalf("security.txt: %d %q", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type %q", ct)
	}
}
