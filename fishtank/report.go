package fishtank

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Report is what a tank sends to the panel.
type Report struct {
	Mode    Mode    `json:"mode"`
	Decoys  int     `json:"decoys"`
	Themes  []Theme `json:"themes"`
	Catches []Catch `json:"catches"`
}

const (
	SignatureHeader = "X-Artex-Tank-Signature"
	TimeHeader      = "X-Artex-Tank-Time"
	// MaxReportAge bounds how long a signed report can be replayed.
	MaxReportAge  = 5 * time.Minute
	maxPerReport  = 200
	reportTimeout = 10 * time.Second
)

// Sign returns the signature of a report body sent at a time.
func Sign(secret, at string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(at + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Verify checks the signature and the age of a report.
func Verify(secret, at, signature string, body []byte, now time.Time) bool {
	sec, err := strconv.ParseInt(at, 10, 64)
	if err != nil || secret == "" || now.Sub(time.Unix(sec, 0)).Abs() > MaxReportAge {
		return false
	}
	return hmac.Equal([]byte(Sign(secret, at, body)), []byte(signature))
}

func (t *Tank) report(since time.Time) Report {
	r := Report{Mode: t.opts.Mode, Themes: t.plan.Themes, Catches: []Catch{}}
	t.mu.Lock()
	r.Decoys = len(t.decoys)
	t.mu.Unlock()
	for _, c := range t.Catches() {
		if c.LastSeen.After(since) {
			r.Catches = append(r.Catches, c)
		}
	}
	// Oldest first, so what does not fit is newer and goes with the next report.
	slices.Reverse(r.Catches)
	r.Catches = r.Catches[:min(len(r.Catches), maxPerReport)]
	return r
}

// ReportTo sends what changed to the panel until ctx ends. A panel that is away
// costs nothing: the changes go with a later report.
func (t *Tank) ReportTo(ctx context.Context, endpoint, secret string, every time.Duration) {
	client := &http.Client{Timeout: reportTimeout}
	var sent time.Time
	failed := false
	for {
		r := t.report(sent)
		err := send(ctx, client, endpoint, secret, r)
		switch {
		case err == nil && len(r.Catches) > 0:
			sent = r.Catches[len(r.Catches)-1].LastSeen
		case err != nil && !failed:
			log.Printf("[tank] report to the panel: %v", err)
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func send(ctx context.Context, client *http.Client, endpoint, secret string, r Report) error {
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TimeHeader, at)
	req.Header.Set(SignatureHeader, Sign(secret, at, body))
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the panel answered %s", resp.Status)
	}
	return nil
}
