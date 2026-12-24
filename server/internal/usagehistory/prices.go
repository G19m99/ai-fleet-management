package usagehistory

import (
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

// Price is USD per million tokens for one model at standard speed.
type Price struct {
	Input        float64 `json:"input"`
	CacheWrite5m float64 `json:"cache_write_5m"`
	CacheWrite1h float64 `json:"cache_write_1h"`
	CacheRead    float64 `json:"cache_read"`
	Output       float64 `json:"output"`
}

// tieredPrice applies Above to requests whose prompt (all input tokens,
// including cache reads and writes) exceeds Threshold tokens.
type tieredPrice struct {
	Base      Price
	Threshold int64
	Above     Price
}

// fastMultiplier is the fast-mode premium on models that offer it; cache
// multipliers apply on top of the fast-mode base price.
const fastMultiplier = 2.0

// prices are Anthropic first-party API rates, checked against
// https://platform.claude.com/docs/en/about-claude/pricing on 2026-12-24.
// Cache writes are 1.25x (5m) and 2x (1h) of base input; cache reads are
// 0.1x, except 0.025x on Fable / Mythos 5.1 and 5.2, and 0.05x on
// Opus / Sonnet 5.5 and 5.6.
//
// A Claude model missing from this table gets the price the pricing page
// lists for it (see priceFeed); until one is known it is priced as the
// nearest version of its family and reported as an estimate.
var prices = map[string]tieredPrice{
	"claude-fable-5-2":  {Base: Price{8, 10, 16, 0.20, 40}},
	"claude-mythos-5-2": {Base: Price{8, 10, 16, 0.20, 40}},
	"claude-fable-5-1":  {Base: Price{10, 12.5, 20, 0.25, 50}},
	"claude-mythos-5-1": {Base: Price{10, 12.5, 20, 0.25, 50}},
	"claude-fable-5":    {Base: Price{10, 12.5, 20, 1, 50}},
	"claude-opus-5-6":   {Base: Price{4, 5, 8, 0.20, 20}},
	"claude-opus-5-5":   {Base: Price{4, 5, 8, 0.20, 20}},
	"claude-opus-5":     {Base: Price{5, 6.25, 10, 0.50, 25}},
	"claude-opus-4-8":   {Base: Price{5, 6.25, 10, 0.50, 25}},
	"claude-opus-4-7":   {Base: Price{5, 6.25, 10, 0.50, 25}},
	"claude-opus-4-6":   {Base: Price{5, 6.25, 10, 0.50, 25}},
	"claude-sonnet-5-6": {Base: Price{2, 2.5, 4, 0.10, 10}},
	"claude-sonnet-5-5": {Base: Price{2, 2.5, 4, 0.10, 10}},
	"claude-sonnet-5":   {Base: Price{2, 2.5, 4, 0.20, 10}},
	"claude-sonnet-4-6": {Base: Price{3, 3.75, 6, 0.30, 15}},
	"claude-haiku-5-5": {
		Base:      Price{0.10, 0.125, 0.20, 0.01, 0.50},
		Threshold: 100_000,
		Above:     Price{0.50, 0.625, 1, 0.05, 2.50},
	},
	"claude-haiku-4-5": {Base: Price{1, 1.25, 2, 0.10, 5}},
}

// fastModels offer fast mode at fastMultiplier times the standard price.
var fastModels = map[string]bool{
	"claude-fable-5-2":  true,
	"claude-mythos-5-2": true,
	"claude-opus-5-6":   true,
	"claude-opus-5-5":   true,
	"claude-opus-5":     true,
	"claude-opus-4-8":   true,
}

var dateSuffixRE = regexp.MustCompile(`-\d{8}$`)

// NormalizeModel maps a reported model id onto a price-table key:
// lowercase, no "[1m]"-style suffix, no "-YYYYMMDD" snapshot date.
func NormalizeModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '['); i > 0 {
		m = m[:i]
	}
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimPrefix(m, "anthropic.")
	return dateSuffixRE.ReplaceAllString(m, "")
}

// PriceKind says how a model's price was found.
type PriceKind int

const (
	// PriceNone means the model has no price, so its cost is 0 (e.g. Codex models).
	PriceNone PriceKind = iota
	// PriceExact is a published price for this model.
	PriceExact
	// PriceEstimated is the price of the nearest known version of the same
	// family, used for a Claude model that has no published price yet.
	PriceEstimated
)

// modelPrice is what requests on one model cost.
type modelPrice struct {
	tieredPrice
	// fast is the fast-mode multiplier; 1 when the model has no fast mode.
	fast float64
}

type versionedModel struct {
	version int
	model   string
}

// priceBook is an immutable snapshot of every known price. A new snapshot
// replaces the current one whenever the known prices change.
type priceBook struct {
	// exact holds the built-in table plus the learned prices of models the
	// table does not have.
	exact map[string]modelPrice
	// learned is everything read from the pricing page, kept so a later
	// refresh can add to it.
	learned map[string]modelPrice
	// families lists the known models of each family, oldest version first.
	families map[string][]versionedModel
}

var currentBook atomic.Pointer[priceBook]

func init() { currentBook.Store(newPriceBook(nil)) }

// setLearnedPrices replaces the prices learned from the pricing page. Cached
// usage totals are recomputed the next time they are read.
func setLearnedPrices(learned map[string]modelPrice) {
	if maps.Equal(currentBook.Load().learned, learned) {
		return
	}
	currentBook.Store(newPriceBook(learned))
}

func newPriceBook(learned map[string]modelPrice) *priceBook {
	b := &priceBook{
		exact:    make(map[string]modelPrice, len(prices)+len(learned)),
		learned:  learned,
		families: map[string][]versionedModel{},
	}
	maps.Copy(b.exact, learned)
	for model, tp := range prices {
		mp := modelPrice{tieredPrice: tp, fast: 1}
		if fastModels[model] {
			mp.fast = fastMultiplier
		}
		b.exact[model] = mp
	}
	for model := range b.exact {
		if family, version, ok := modelVersion(model); ok {
			b.families[family] = append(b.families[family], versionedModel{version, model})
		}
	}
	for _, list := range b.families {
		sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })
	}
	return b
}

var familyRE = regexp.MustCompile(`^claude-(opus|sonnet|haiku|fable|mythos)-(\d{1,2})(?:-(\d{1,2}))?$`)

// modelVersion splits a normalized id such as "claude-fable-5-2" into its
// family and a sortable version (502). ok is false for any other id.
func modelVersion(model string) (family string, version int, ok bool) {
	m := familyRE.FindStringSubmatch(model)
	if m == nil {
		return "", 0, false
	}
	major, _ := strconv.Atoi(m[2])
	minor := 0
	if m[3] != "" {
		minor, _ = strconv.Atoi(m[3])
	}
	return m[1], major*100 + minor, true
}

// lookup returns the price of a normalized model id. A version the book does
// not know is priced as the newest known version of its family that is not
// newer than it, or the oldest known version when every one is newer.
func (b *priceBook) lookup(model string) (modelPrice, PriceKind) {
	if mp, ok := b.exact[model]; ok {
		return mp, PriceExact
	}
	family, version, ok := modelVersion(model)
	if !ok || len(b.families[family]) == 0 {
		return modelPrice{}, PriceNone
	}
	list := b.families[family]
	base := list[0]
	for _, known := range list {
		if known.version > version {
			break
		}
		base = known
	}
	return b.exact[base.model], PriceEstimated
}

// Cost returns the API-equivalent USD cost of one record and how its price
// was found. The cost is 0 when kind is PriceNone.
func Cost(r Record) (usd float64, kind PriceKind) {
	mp, kind := currentBook.Load().lookup(NormalizeModel(r.Model))
	if kind == PriceNone {
		return 0, PriceNone
	}
	p := mp.Base
	if mp.Threshold > 0 && r.PromptTokens() > mp.Threshold {
		p = mp.Above
	}
	mult := 1.0
	if strings.EqualFold(strings.TrimSpace(r.Speed), "fast") {
		mult = mp.fast
	}
	usd = (float64(r.In)*p.Input +
		float64(r.CacheWrite5m)*p.CacheWrite5m +
		float64(r.CacheWrite1h)*p.CacheWrite1h +
		float64(r.CacheRead)*p.CacheRead +
		float64(r.Out)*p.Output) * mult / 1e6
	return usd, kind
}
