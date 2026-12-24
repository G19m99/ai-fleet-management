package usagehistory

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// pricingFixture is cut from Anthropic's pricing page as served on 2026-12-24:
// the model table, the prompt caching section, and the fast mode and batch
// sections (the batch table is a decoy that must not be read as prices).
func pricingFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/pricing.md")
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

func mustParsePricingPage(t *testing.T, page []byte) map[string]modelPrice {
	t.Helper()
	got, err := parsePricingPage(page)
	if err != nil {
		t.Fatalf("parsePricingPage: %v", err)
	}
	return got
}

func TestParsePricingPageReadsModelRows(t *testing.T) {
	got := mustParsePricingPage(t, pricingFixture(t))
	cases := []struct {
		model string
		want  Price
		fast  float64
	}{
		{"claude-fable-5-2", Price{8, 10, 16, 0.20, 40}, 2},
		{"claude-opus-5", Price{5, 6.25, 10, 0.50, 25}, 2},
		{"claude-sonnet-5-6", Price{2, 2.5, 4, 0.10, 10}, 1},
		// Cells carrying footnote markers.
		{"claude-sonnet-5", Price{2, 2.5, 4, 0.20, 10}, 1},
		// Rows whose name is followed by a linked note.
		{"claude-mythos-5", Price{10, 12.5, 20, 1, 50}, 1},
		{"claude-opus-4-1", Price{15, 18.75, 30, 1.50, 75}, 1},
		// On the page but not in the built-in table.
		{"claude-opus-4-5", Price{5, 6.25, 10, 0.50, 25}, 1},
	}
	for _, c := range cases {
		mp, ok := got[c.model]
		if !ok {
			t.Fatalf("%s was not read from the page", c.model)
		}
		if mp.Base != c.want || mp.Threshold != 0 || mp.fast != c.fast {
			t.Fatalf("%s = %+v, want base %+v and fast x%v", c.model, mp, c.want, c.fast)
		}
	}
}

func TestParsePricingPageReadsPromptSizeTiers(t *testing.T) {
	haiku, ok := mustParsePricingPage(t, pricingFixture(t))["claude-haiku-5-5"]
	if !ok {
		t.Fatal("claude-haiku-5-5 was not read from the page")
	}
	want := tieredPrice{
		Base:      Price{0.10, 0.125, 0.20, 0.01, 0.50},
		Threshold: 100_000,
		Above:     Price{0.50, 0.625, 1, 0.05, 2.50},
	}
	if haiku.tieredPrice != want {
		t.Fatalf("haiku 5.5 = %+v, want %+v", haiku.tieredPrice, want)
	}
}

func TestParsePricingPageAgreesWithBuiltInTable(t *testing.T) {
	got := mustParsePricingPage(t, pricingFixture(t))
	for model, want := range prices {
		mp, ok := got[model]
		if !ok {
			t.Errorf("%s is in the built-in table but not on the page", model)
			continue
		}
		if mp.tieredPrice != want {
			t.Errorf("%s: page says %+v, built-in table says %+v", model, mp.tieredPrice, want)
		}
	}
}

func TestParsePricingPageLearnsAModelReleasedLater(t *testing.T) {
	page := string(pricingFixture(t))
	page = strings.Replace(page,
		"| Claude Fable 5.2 | $8 / MTok |",
		"| Claude Fable 5.3 | $6 / MTok | $7.50 / MTok | $12 / MTok | $0.15 / MTok | $30 / MTok |\n| Claude Fable 5.2 | $8 / MTok |", 1)
	page = strings.Replace(page,
		"| Claude Fable 5.2 | $16 USD / MTok |",
		"| Claude Fable 5.3 | $12 USD / MTok | $60 USD / MTok |\n| Claude Fable 5.2 | $16 USD / MTok |", 1)

	mp, ok := mustParsePricingPage(t, []byte(page))["claude-fable-5-3"]
	if !ok {
		t.Fatal("claude-fable-5-3 was not read from the page")
	}
	if mp.Base != (Price{6, 7.5, 12, 0.15, 30}) || mp.fast != 2 {
		t.Fatalf("fable 5.3 = %+v, want $6/$30 with fast x2", mp)
	}
}

func TestParsePricingPageSkipsARowThatMakesNoSense(t *testing.T) {
	// Output cheaper than input: the row is dropped, the rest of the page is kept.
	page := strings.Replace(string(pricingFixture(t)),
		"| Claude Opus 4.5 | $5 / MTok | $6.25 / MTok | $10 / MTok | $0.50 / MTok | $25 / MTok |",
		"| Claude Opus 4.5 | $5 / MTok | $6.25 / MTok | $10 / MTok | $0.50 / MTok | $2 / MTok |", 1)
	got := mustParsePricingPage(t, []byte(page))
	if _, ok := got["claude-opus-4-5"]; ok {
		t.Fatal("a row with output cheaper than input should be skipped")
	}
	if _, ok := got["claude-fable-5-2"]; !ok {
		t.Fatal("the other rows should still be read")
	}
}

func TestParsePricingPageRejectsPagesItCannotTrust(t *testing.T) {
	fixture := string(pricingFixture(t))
	cases := map[string]string{
		"empty":           "",
		"html":            "<!DOCTYPE html><html><body>Pricing</body></html>",
		"renamed columns": strings.Replace(fixture, "Base input tokens", "Input", 1),
		"another unit":    strings.ReplaceAll(fixture, "/ MTok", "/ KTok"),
		// Every price is well-formed but none matches a price we already know.
		"prices we cannot confirm": strings.ReplaceAll(fixture, "| $", "| $1"),
	}
	for name, page := range cases {
		if got, err := parsePricingPage([]byte(page)); err == nil {
			t.Errorf("%s: parsed %d models, want an error", name, len(got))
		}
	}
}

func TestParsePricingPageDoesNotMistakeAVariantForTheModel(t *testing.T) {
	// A differently named product on the same version must not set the model's price.
	page := strings.Replace(string(pricingFixture(t)),
		"| Claude Fable 5.2 | $8 / MTok |",
		"| Claude Fable 5.3 Lite | $1 / MTok | $1.25 / MTok | $2 / MTok | $0.10 / MTok | $5 / MTok |\n| Claude Fable 5.2 | $8 / MTok |", 1)
	if mp, ok := mustParsePricingPage(t, []byte(page))["claude-fable-5-3"]; ok {
		t.Fatalf("\"Claude Fable 5.3 Lite\" was read as claude-fable-5-3: %+v", mp)
	}
}
