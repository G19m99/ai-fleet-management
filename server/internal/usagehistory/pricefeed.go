package usagehistory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// pricingPageURL is Anthropic's pricing page as markdown.
	pricingPageURL = "https://platform.claude.com/docs/en/about-claude/pricing.md"
	// pricesFileName holds the learned prices inside the usage directory.
	pricesFileName = "prices.json"
	// priceRetryInterval is the least time between two reads of the page.
	priceRetryInterval = time.Hour
	// maxPricingPageBytes bounds how much of the page is read.
	maxPricingPageBytes = 4 << 20
)

// priceFeed learns the price of Claude models the built-in table does not
// have. The first time such a model is recorded or shown it reads Anthropic's
// pricing page, at most once per priceRetryInterval, and keeps what it finds
// in <usage-dir>/prices.json. Until the page lists the model its cost is an
// estimate (see priceBook.lookup). The zero client keeps the feed off.
type priceFeed struct {
	mu      sync.Mutex
	dir     string
	client  *http.Client
	url     string
	now     func() time.Time
	lastTry time.Time
	busy    bool
	// wg tracks refreshes started by notice.
	wg sync.WaitGroup
}

var defaultFeed = &priceFeed{url: pricingPageURL, now: time.Now}

// ConfigurePriceFeed turns on price learning: prices saved in dir are loaded
// now, and client is used to read the pricing page when a model without a
// price turns up. A nil client turns the feed off; an empty dir keeps learned
// prices in memory only.
func ConfigurePriceFeed(dir string, client *http.Client) { defaultFeed.configure(dir, client) }

func (f *priceFeed) configure(dir string, client *http.Client) {
	dir = strings.TrimSpace(dir)
	f.mu.Lock()
	f.dir, f.client = dir, client
	f.mu.Unlock()
	if dir == "" || client == nil {
		return
	}
	saved, err := loadPrices(dir)
	if err != nil {
		log.WithError(err).Warn("usage history: ignoring saved model prices")
		return
	}
	if len(saved) > 0 {
		setLearnedPrices(saved)
	}
}

// notice is told about every model seen without an exact price. It starts a
// background refresh when one is due.
func (f *priceFeed) notice(model string) {
	if !f.claim(model) {
		return
	}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		if err := f.refresh(); err != nil {
			log.WithError(err).Warn("usage history: could not read model prices; models without a price stay estimated")
		}
	}()
}

// claim reports whether model warrants reading the pricing page now, and if
// so reserves the attempt: the caller must then call refresh.
func (f *priceFeed) claim(model string) bool {
	if _, known := currentBook.Load().exact[model]; known {
		return false
	}
	if _, _, ok := modelVersion(model); !ok {
		return false // not a Claude model the page could list
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == nil || f.busy {
		return false
	}
	now := f.now()
	if !f.lastTry.IsZero() && now.Sub(f.lastTry) < priceRetryInterval {
		return false
	}
	f.lastTry, f.busy = now, true
	return true
}

// refresh reads the pricing page and adds its prices to the learned ones.
// On any failure the prices already known are kept.
func (f *priceFeed) refresh() error {
	defer func() {
		f.mu.Lock()
		f.busy = false
		f.mu.Unlock()
	}()
	f.mu.Lock()
	dir, client, url := f.dir, f.client, f.url
	f.mu.Unlock()
	if client == nil {
		return errors.New("price feed is off")
	}
	page, err := fetchPricingPage(client, url)
	if err != nil {
		return err
	}
	parsed, err := parsePricingPage(page)
	if err != nil {
		return err
	}
	book := currentBook.Load()
	merged := maps.Clone(book.learned)
	if merged == nil {
		merged = map[string]modelPrice{}
	}
	var added []string
	for id, mp := range parsed {
		if _, known := book.exact[id]; !known {
			added = append(added, id)
		}
		merged[id] = mp
	}
	setLearnedPrices(merged)
	if len(added) > 0 {
		sort.Strings(added)
		log.Infof("usage history: learned prices for %s from %s", strings.Join(added, ", "), url)
	}
	if dir == "" {
		return nil
	}
	return savePrices(dir, url, f.now(), merged)
}

func fetchPricingPage(client *http.Client, url string) ([]byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("pricing page: %w", err)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("usage history: pricing page close failed")
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pricing page: HTTP %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPricingPageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("pricing page: %w", err)
	}
	if len(data) > maxPricingPageBytes {
		return nil, errors.New("pricing page: larger than expected")
	}
	return data, nil
}

// savedPrices is the layout of prices.json.
type savedPrices struct {
	Source    string                `json:"source"`
	FetchedAt time.Time             `json:"fetched_at"`
	Models    map[string]savedPrice `json:"models"`
}

// savedPrice is one model in prices.json, in USD per million tokens. Above
// applies to requests whose prompt is over AboveTokens tokens.
type savedPrice struct {
	Price
	AboveTokens int64   `json:"above_tokens,omitempty"`
	Above       *Price  `json:"above,omitempty"`
	Fast        float64 `json:"fast_multiplier,omitempty"`
}

func savePrices(dir, source string, at time.Time, learned map[string]modelPrice) error {
	out := savedPrices{Source: source, FetchedAt: at.UTC(), Models: make(map[string]savedPrice, len(learned))}
	for id, mp := range learned {
		sp := savedPrice{Price: mp.Base}
		if mp.Threshold > 0 {
			above := mp.Above
			sp.AboveTokens, sp.Above = mp.Threshold, &above
		}
		if mp.fast > 1 {
			sp.Fast = mp.fast
		}
		out.Models[id] = sp
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, pricesFileName)
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadPrices reads prices.json from dir. A missing file is not an error.
// Entries that do not look like a price are dropped.
func loadPrices(dir string) (map[string]modelPrice, error) {
	data, err := os.ReadFile(filepath.Join(dir, pricesFileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var in savedPrices
	if err = json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", pricesFileName, err)
	}
	out := make(map[string]modelPrice, len(in.Models))
	for id, sp := range in.Models {
		if _, _, ok := modelVersion(id); !ok || !sp.Price.plausible() {
			continue
		}
		mp := modelPrice{tieredPrice: tieredPrice{Base: sp.Price}, fast: 1}
		if sp.AboveTokens > 0 && sp.Above != nil && sp.Above.plausible() {
			mp.Threshold, mp.Above = sp.AboveTokens, *sp.Above
		}
		if sp.Fast > 1 && sp.Fast <= 10 {
			mp.fast = sp.Fast
		}
		out[id] = mp
	}
	return out, nil
}
