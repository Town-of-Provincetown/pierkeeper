package insurance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

// TestLiveFixtures reads the real certificates in docs/superpowers/specs/fixtures/coi (ignored
// by git) with the real model. It runs only with HARBOR_CLAUDE_LIVE_TEST=1 and a credential:
// it spends a few cents per file, so it is for a developer's machine, never CI.
// The fixtures hold personal data. The test never logs a field value, only token counts.
// The expected values are in the ignored file expected.json, a list of objects with the keys
// file, policyNumber, hullId, expiryDate and liabilityCents. An empty hullId and a
// liabilityCents of 0 are not checked.
func TestLiveFixtures(t *testing.T) {
	if os.Getenv("HARBOR_CLAUDE_LIVE_TEST") != "1" {
		t.Skip("set HARBOR_CLAUDE_LIVE_TEST=1 to read the fixtures with the real model")
	}
	if !config.ClaudeConfigured() {
		t.Skip("no Claude credential in the environment")
	}
	dir := filepath.Join("..", "..", "..", "docs", "superpowers", "specs", "fixtures", "coi")
	raw, err := os.ReadFile(filepath.Join(dir, "expected.json"))
	if err != nil {
		t.Skip("expected.json is missing in the fixtures folder")
	}
	var cases []struct {
		File           string `json:"file"`
		PolicyNumber   string `json:"policyNumber"`
		HullID         string `json:"hullId"`
		ExpiryDate     string `json:"expiryDate"`
		LiabilityCents int64  `json:"liabilityCents"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal("expected.json is not valid")
	}
	reader := NewClaudeReader(config.Load().AnthropicModel, "", "")
	for _, c := range cases {
		t.Run(c.File, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(dir, c.File))
			if err != nil {
				t.Skip("fixture missing")
			}
			modelBytes, _, err := PrepareForModel(context.Background(), data, "application/pdf")
			if err != nil {
				t.Fatal("the read failed")
			}
			raw, usage, err := reader.Read(context.Background(), Input{Bytes: modelBytes, ContentType: "application/pdf"})
			if err != nil {
				t.Fatal("the read failed")
			}
			t.Logf("tokens in=%d out=%d", usage.InputTokens, usage.OutputTokens)
			d := Normalize(raw, time.Now())
			if !d.Readable || d.Fields.PolicyNumber == nil || *d.Fields.PolicyNumber != c.PolicyNumber {
				t.Fatal("policy number missing or different")
			}
			if d.Fields.ExpiryDate == nil || *d.Fields.ExpiryDate != c.ExpiryDate {
				t.Fatal("expiry date missing or different")
			}
			if c.HullID != "" && (d.Fields.HullID == nil || *d.Fields.HullID != c.HullID) {
				t.Fatal("hull id missing or different")
			}
			if c.LiabilityCents > 0 && (d.Fields.LiabilityLimitCents == nil || *d.Fields.LiabilityLimitCents != c.LiabilityCents) {
				t.Fatal("liability limit missing or different")
			}
		})
	}
}
