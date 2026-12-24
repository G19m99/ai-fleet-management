package usagehistory

import (
	"math"
	"testing"
)

func approx(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("cost = %.10f, want %.10f", got, want)
	}
}

func TestCostOpus55AllBuckets(t *testing.T) {
	r := Record{Model: "claude-opus-5-5", In: 1_000_000, Out: 1_000_000, CacheRead: 1_000_000, CacheWrite5m: 1_000_000, CacheWrite1h: 1_000_000}
	got, kind := Cost(r)
	if kind != PriceExact {
		t.Fatal("opus 5.5 should be priced")
	}
	approx(t, got, 4+20+0.20+5+8)
}

func TestCostCurrentGenerationModels(t *testing.T) {
	cases := []struct {
		model string
		want  float64
	}{
		{"claude-fable-5-2", 8 + 40 + 0.20 + 10 + 16},
		{"claude-mythos-5-2", 8 + 40 + 0.20 + 10 + 16},
		{"claude-opus-5-6", 4 + 20 + 0.20 + 5 + 8},
		{"claude-sonnet-5-6", 2 + 10 + 0.10 + 2.5 + 4},
	}
	for _, c := range cases {
		r := Record{Model: c.model, In: 1_000_000, Out: 1_000_000, CacheRead: 1_000_000, CacheWrite5m: 1_000_000, CacheWrite1h: 1_000_000}
		got, kind := Cost(r)
		if kind != PriceExact {
			t.Fatalf("%s should have an exact price, got kind %d", c.model, kind)
		}
		approx(t, got, c.want)
	}
}

func TestCostHaikuTierByPromptSize(t *testing.T) {
	small := Record{Model: "claude-haiku-5-5", In: 50_000, CacheRead: 50_000, Out: 1_000}
	got, _ := Cost(small)
	approx(t, got, (50_000*0.10+50_000*0.01+1_000*0.50)/1e6)

	big := Record{Model: "claude-haiku-5-5", In: 50_000, CacheRead: 50_001, Out: 1_000}
	got, _ = Cost(big)
	approx(t, got, (50_000*0.50+50_001*0.05+1_000*2.50)/1e6)
}

func TestCostFastModeOnlyOnFastModels(t *testing.T) {
	fast := Record{Model: "claude-opus-5-5", Out: 1_000_000, Speed: "fast"}
	got, _ := Cost(fast)
	approx(t, got, 40)

	sonnet := Record{Model: "claude-sonnet-5-5", Out: 1_000_000, Speed: "fast"}
	got, _ = Cost(sonnet)
	approx(t, got, 10)

	fable := Record{Model: "claude-fable-5-2", In: 1_000_000, Out: 1_000_000, Speed: "fast"}
	got, _ = Cost(fable)
	approx(t, got, 16+80)

	opus56 := Record{Model: "claude-opus-5-6", In: 1_000_000, Out: 1_000_000, Speed: "fast"}
	got, _ = Cost(opus56)
	approx(t, got, 8+40)
}

func TestCostNormalizesModelAndRejectsUnknown(t *testing.T) {
	got, kind := Cost(Record{Model: "claude-haiku-4-5-20251001", Out: 1_000_000})
	if kind != PriceExact {
		t.Fatal("dated haiku 4.5 should be priced")
	}
	approx(t, got, 5)
	if _, kind = Cost(Record{Model: "claude-opus-5-5[1m]", In: 1}); kind != PriceExact {
		t.Fatal("[1m] suffix should be stripped")
	}
	if _, kind = Cost(Record{Model: "gpt-5.5-codex", In: 1000}); kind != PriceNone {
		t.Fatal("codex models have no price")
	}
}

func TestCostEstimatesUnknownVersionFromNearestInFamily(t *testing.T) {
	cases := []struct {
		model string
		want  float64 // cost of 1M output tokens
	}{
		{"claude-fable-5-3", 40},     // a new Fable is priced as Fable 5.2
		{"claude-mythos-6", 40},      // as Mythos 5.2
		{"claude-opus-5-7", 20},      // as Opus 5.6
		{"claude-sonnet-6", 10},      // as Sonnet 5.6
		{"claude-opus-5-1", 25},      // between Opus 5 and 5.5: the nearest older one
		{"claude-opus-4-5", 25},      // older than every known Opus: the oldest known
		{"claude-fable-5-3[1m]", 40}, // suffixes are stripped first
	}
	for _, c := range cases {
		got, kind := Cost(Record{Model: c.model, Out: 1_000_000})
		if kind != PriceEstimated {
			t.Fatalf("%s: kind = %d, want PriceEstimated", c.model, kind)
		}
		approx(t, got, c.want)
	}
}

func TestCostEstimateKeepsFastModeOfItsBaseModel(t *testing.T) {
	got, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000, Speed: "fast"})
	if kind != PriceEstimated {
		t.Fatalf("kind = %d, want PriceEstimated", kind)
	}
	approx(t, got, 80)

	// Sonnet has no fast mode, so neither does an estimate based on it.
	got, _ = Cost(Record{Model: "claude-sonnet-6", Out: 1_000_000, Speed: "fast"})
	approx(t, got, 10)
}

func TestCostHasNoEstimateOutsideKnownFamilies(t *testing.T) {
	for _, model := range []string{"gpt-5.5-codex", "claude-zephyr-1", "claude-3-5-sonnet", "claude-fable", ""} {
		if usd, kind := Cost(Record{Model: model, Out: 1_000_000}); kind != PriceNone || usd != 0 {
			t.Fatalf("%q: cost = %v, kind = %d, want no price", model, usd, kind)
		}
	}
}
