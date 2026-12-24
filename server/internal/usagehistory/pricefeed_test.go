package usagehistory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// fable53 is a price for a model the built-in table does not have.
var fable53 = modelPrice{tieredPrice: tieredPrice{Base: Price{6, 7.5, 12, 0.15, 30}}, fast: 2}

func learn(t *testing.T, learned map[string]modelPrice) {
	t.Helper()
	setLearnedPrices(learned)
	t.Cleanup(func() { setLearnedPrices(nil) })
}

// pageWithFable53 is the pricing page after a (made-up) Fable 5.3 release.
func pageWithFable53(t *testing.T) string {
	t.Helper()
	page := string(pricingFixture(t))
	page = strings.Replace(page,
		"| Claude Fable 5.2 | $8 / MTok |",
		"| Claude Fable 5.3 | $6 / MTok | $7.50 / MTok | $12 / MTok | $0.15 / MTok | $30 / MTok |\n| Claude Fable 5.2 | $8 / MTok |", 1)
	return strings.Replace(page,
		"| Claude Fable 5.2 | $16 USD / MTok |",
		"| Claude Fable 5.3 | $12 USD / MTok | $60 USD / MTok |\n| Claude Fable 5.2 | $16 USD / MTok |", 1)
}

// pricingServer serves whatever page currently holds and counts requests.
type pricingServer struct {
	*httptest.Server
	page   atomic.Pointer[string]
	status atomic.Int64
	hits   atomic.Int64
}

func newPricingServer(t *testing.T, page string) *pricingServer {
	t.Helper()
	s := &pricingServer{}
	s.page.Store(&page)
	s.status.Store(http.StatusOK)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		w.WriteHeader(int(s.status.Load()))
		_, _ = w.Write([]byte(*s.page.Load()))
	}))
	t.Cleanup(s.Close)
	return s
}

// testFeed is a feed reading from srv with a clock the test moves by hand.
func testFeed(t *testing.T, srv *pricingServer, dir string) (*priceFeed, *time.Time) {
	t.Helper()
	now := time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)
	f := &priceFeed{url: srv.URL, now: func() time.Time { return now }}
	f.configure(dir, srv.Client())
	t.Cleanup(func() {
		f.wg.Wait()
		setLearnedPrices(nil)
	})
	return f, &now
}

func TestLearnedPriceReplacesTheEstimate(t *testing.T) {
	if usd, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000}); kind != PriceEstimated || usd != 40 {
		t.Fatalf("before learning: cost = %v, kind = %d, want the Fable 5.2 estimate", usd, kind)
	}
	learn(t, map[string]modelPrice{"claude-fable-5-3": fable53})

	usd, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000})
	if kind != PriceExact {
		t.Fatalf("kind = %d, want PriceExact", kind)
	}
	approx(t, usd, 30)
	usd, _ = Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000, Speed: "fast"})
	approx(t, usd, 60)

	// The next unknown version is now estimated from the learned one.
	usd, kind = Cost(Record{Model: "claude-fable-5-4", Out: 1_000_000})
	if kind != PriceEstimated {
		t.Fatalf("fable 5.4: kind = %d, want PriceEstimated", kind)
	}
	approx(t, usd, 30)
}

func TestBuiltInPriceWinsOverALearnedOne(t *testing.T) {
	learn(t, map[string]modelPrice{"claude-opus-5-5": fable53})
	usd, kind := Cost(Record{Model: "claude-opus-5-5", Out: 1_000_000})
	if kind != PriceExact {
		t.Fatalf("kind = %d, want PriceExact", kind)
	}
	approx(t, usd, 20)
}

func TestQueryRepricesCachedFilesWhenAPriceIsLearned(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	appendRecords(t, filepath.Join(dir, "2026-12.jsonl"),
		Record{TS: ts, Src: SrcProxy, Provider: "claude", Account: "a@x", Model: "claude-fable-5-3", Out: 1_000_000})
	store := &Store{}

	before := rowsByModel(t, store, dir)["claude-fable-5-3"]
	approx(t, before.CostUSD, 40)
	if before.Estimated != 1 {
		t.Fatalf("before learning: %+v, want an estimate", before)
	}

	learn(t, map[string]modelPrice{"claude-fable-5-3": fable53})
	after := rowsByModel(t, store, dir)["claude-fable-5-3"]
	approx(t, after.CostUSD, 30)
	if after.Estimated != 0 {
		t.Fatalf("after learning: %+v, want an exact price", after)
	}
}

func TestPriceFeedLearnsAnUnknownModelFromThePage(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	dir := t.TempDir()
	f, _ := testFeed(t, srv, dir)

	if !f.claim("claude-fable-5-3") {
		t.Fatal("an unknown Claude model should start a refresh")
	}
	if err := f.refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	usd, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000})
	if kind != PriceExact {
		t.Fatalf("kind = %d, want PriceExact after the refresh", kind)
	}
	approx(t, usd, 30)

	saved, err := os.ReadFile(filepath.Join(dir, pricesFileName))
	if err != nil {
		t.Fatalf("saved prices: %v", err)
	}
	if !strings.Contains(string(saved), `"claude-fable-5-3"`) {
		t.Fatalf("saved prices do not list the new model: %s", saved)
	}
	// Known now, so seeing it again asks for nothing, however much later.
	f.now = func() time.Time { return time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC) }
	if f.claim("claude-fable-5-3") {
		t.Fatal("a model with a learned price should not start another refresh")
	}
}

func TestPriceFeedOnlyAsksForClaudeModelsItCannotPrice(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	f, _ := testFeed(t, srv, t.TempDir())
	for _, model := range []string{"claude-opus-5-5", "gpt-5.5-codex", "claude-zephyr-1", ""} {
		if f.claim(model) {
			t.Fatalf("%q should not start a refresh", model)
		}
	}
}

func TestPriceFeedWaitsAnHourBetweenAttempts(t *testing.T) {
	// The page does not list the model yet, so it stays unknown.
	srv := newPricingServer(t, string(pricingFixture(t)))
	f, now := testFeed(t, srv, t.TempDir())

	if !f.claim("claude-fable-5-3") {
		t.Fatal("first sighting should start a refresh")
	}
	if f.claim("claude-fable-5-3") {
		t.Fatal("a refresh is already running")
	}
	if err := f.refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1}); kind != PriceEstimated {
		t.Fatalf("kind = %d, want the model to stay estimated", kind)
	}

	*now = now.Add(59 * time.Minute)
	if f.claim("claude-fable-5-3") {
		t.Fatal("should wait an hour before asking again")
	}
	*now = now.Add(2 * time.Minute)
	if !f.claim("claude-fable-5-3") {
		t.Fatal("should ask again after an hour")
	}
}

func TestPriceFeedKeepsWhatItKnowsWhenThePageIsBad(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	dir := t.TempDir()
	f, _ := testFeed(t, srv, dir)
	if err := f.refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	for name, breakPage := range map[string]func(){
		"server error": func() { srv.status.Store(http.StatusBadGateway) },
		"unreadable page": func() {
			srv.status.Store(http.StatusOK)
			html := "<!DOCTYPE html><html><body>Pricing</body></html>"
			srv.page.Store(&html)
		},
	} {
		breakPage()
		if err := f.refresh(); err == nil {
			t.Fatalf("%s: refresh should fail", name)
		}
		if _, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1}); kind != PriceExact {
			t.Fatalf("%s: the learned price was lost", name)
		}
	}
	// A model that later leaves the page keeps the price it was learned at.
	srv.status.Store(http.StatusOK)
	without := string(pricingFixture(t))
	srv.page.Store(&without)
	if err := f.refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1}); kind != PriceExact {
		t.Fatal("a learned price should survive the model leaving the page")
	}
}

func TestPriceFeedLoadsSavedPricesWithoutTheNetwork(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	dir := t.TempDir()
	f, _ := testFeed(t, srv, dir)
	if err := f.refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	hits := srv.hits.Load()
	setLearnedPrices(nil)

	// A restart: a new feed on the same directory.
	restarted, _ := testFeed(t, srv, dir)
	usd, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1_000_000, Speed: "fast"})
	if kind != PriceExact {
		t.Fatalf("kind = %d, want the saved price", kind)
	}
	approx(t, usd, 60)
	if srv.hits.Load() != hits || restarted.claim("claude-fable-5-3") {
		t.Fatal("saved prices should be used without fetching the page again")
	}
}

func TestPriceFeedIsOffUntilConfigured(t *testing.T) {
	f := &priceFeed{url: "http://127.0.0.1:1/unused", now: time.Now}
	if f.claim("claude-fable-5-3") {
		t.Fatal("a feed without a client must not fetch anything")
	}
}

// swapDefaultFeed points the recorder and the query at f for one test.
func swapDefaultFeed(t *testing.T, f *priceFeed) {
	t.Helper()
	old := defaultFeed
	defaultFeed = f
	t.Cleanup(func() {
		f.wg.Wait()
		defaultFeed = old
	})
}

func TestQueryStartsARefreshForAnUnknownClaudeModel(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	f, _ := testFeed(t, srv, t.TempDir())
	swapDefaultFeed(t, f)

	dir := t.TempDir()
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	appendRecords(t, filepath.Join(dir, "2026-12.jsonl"),
		Record{TS: ts, Src: SrcProxy, Provider: "claude", Account: "a@x", Model: "claude-fable-5-3", Out: 1_000_000})
	store := &Store{}
	if row := rowsByModel(t, store, dir)["claude-fable-5-3"]; row.Estimated != 1 {
		t.Fatalf("first read: %+v, want an estimate", row)
	}
	f.wg.Wait()

	row := rowsByModel(t, store, dir)["claude-fable-5-3"]
	approx(t, row.CostUSD, 30)
	if row.Estimated != 0 {
		t.Fatalf("after the refresh: %+v, want the price from the page", row)
	}
}

func TestRecorderStartsARefreshForAnUnknownClaudeModel(t *testing.T) {
	srv := newPricingServer(t, pageWithFable53(t))
	f, _ := testFeed(t, srv, t.TempDir())
	swapDefaultFeed(t, f)

	r := &Recorder{now: time.Now}
	r.Configure(t.TempDir())
	defer r.Configure("")
	r.HandleUsage(context.Background(), coreusage.Record{
		Provider:    "claude",
		Model:       "claude-fable-5-3",
		RequestedAt: time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC),
		Detail:      coreusage.Detail{InputTokens: 10, OutputTokens: 20},
	})
	f.wg.Wait()

	if _, kind := Cost(Record{Model: "claude-fable-5-3", Out: 1}); kind != PriceExact {
		t.Fatalf("kind = %d, want the price learned as soon as the model was used", kind)
	}
}

func TestQueryAsksAgainWhileAShownModelIsStillEstimated(t *testing.T) {
	// The model is used once; the page only lists it some hours later.
	srv := newPricingServer(t, string(pricingFixture(t)))
	f, now := testFeed(t, srv, t.TempDir())
	swapDefaultFeed(t, f)

	dir := t.TempDir()
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	appendRecords(t, filepath.Join(dir, "2026-12.jsonl"),
		Record{TS: ts, Src: SrcProxy, Provider: "claude", Account: "a@x", Model: "claude-fable-5-3", Out: 1_000_000})
	store := &Store{}
	rowsByModel(t, store, dir)
	f.wg.Wait()
	// Read once more so the file is cached with the prices the page did have.
	if row := rowsByModel(t, store, dir)["claude-fable-5-3"]; row.Estimated != 1 {
		t.Fatalf("page without the model: %+v, want an estimate", row)
	}
	f.wg.Wait()

	listed := pageWithFable53(t)
	srv.page.Store(&listed)
	*now = now.Add(2 * time.Hour)
	rowsByModel(t, store, dir) // nothing new in the file: only opening the page asks again
	f.wg.Wait()

	row := rowsByModel(t, store, dir)["claude-fable-5-3"]
	approx(t, row.CostUSD, 30)
	if row.Estimated != 0 {
		t.Fatalf("after the page listed the model: %+v, want its price", row)
	}
}
