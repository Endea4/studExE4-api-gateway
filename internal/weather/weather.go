// Package weather keeps a cached rain-severity level (0-4, matching
// pricing.CalculateRainFee's scale) fresh in the background, so pricing
// requests never wait on a live weather API call. A single reference
// coordinate is polled for the whole operating area (Solo/Surakarta is
// compact enough that one point is a reasonable proxy) rather than
// per-pickup-coordinate lookups, keeping this simple and keeping OpenWeatherMap
// usage far under its free-tier daily quota.
package weather

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

type owmResponse struct {
	Rain struct {
		OneHour   float64 `json:"1h"`
		ThreeHour float64 `json:"3h"`
	} `json:"rain"`
}

// Provider polls OpenWeatherMap's current-weather endpoint on a fixed
// interval and exposes the last-known rain level via RainLevel(). Safe for
// concurrent use.
type Provider struct {
	apiKey    string
	lat, lng  float64
	interval  time.Duration
	client    *http.Client
	rainLevel atomic.Int32
}

// NewProvider builds a Provider. If apiKey is empty, Start is a no-op and
// RainLevel always returns 0 -- matching this codebase's existing pattern
// for optional external integrations (e.g. FCM_CREDENTIALS_FILE) that
// degrade gracefully instead of failing startup.
func NewProvider(apiKey string, lat, lng float64, interval time.Duration) *Provider {
	return &Provider{
		apiKey:   apiKey,
		lat:      lat,
		lng:      lng,
		interval: interval,
		client:   &http.Client{Timeout: 8 * time.Second},
	}
}

// RainLevel returns the most recently fetched rain severity (0-4). Defaults
// to 0 (no surcharge) until the first successful fetch, or permanently if no
// API key is configured.
func (p *Provider) RainLevel() int {
	return int(p.rainLevel.Load())
}

// Start blocks the caller's goroutine, fetching immediately and then on
// every tick of the configured interval, until ctx is cancelled. Call it in
// its own goroutine: `go weatherProvider.Start(ctx)`.
func (p *Provider) Start(ctx context.Context) {
	if p.apiKey == "" {
		log.Println("[weather] OPENWEATHER_API_KEY not set, rain surcharge disabled")
		return
	}
	log.Println("[weather] polling OpenWeatherMap every", p.interval)
	p.fetch()
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.fetch()
		}
	}
}

func (p *Provider) fetch() {
	u := "https://api.openweathermap.org/data/2.5/weather?" + url.Values{
		"lat":   {strconv.FormatFloat(p.lat, 'f', -1, 64)},
		"lon":   {strconv.FormatFloat(p.lng, 'f', -1, 64)},
		"appid": {p.apiKey},
		"units": {"metric"},
	}.Encode()

	resp, err := p.client.Get(u)
	if err != nil {
		log.Printf("[weather] fetch failed: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("[weather] fetch failed: status=%d", resp.StatusCode)
		return
	}

	var data owmResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		log.Printf("[weather] decode failed: %v", err)
		return
	}

	// OpenWeatherMap omits the "rain" object entirely when it isn't raining,
	// so a zero-value struct here correctly means "no rain".
	mmPerHour := data.Rain.OneHour
	if mmPerHour == 0 && data.Rain.ThreeHour > 0 {
		mmPerHour = data.Rain.ThreeHour / 3
	}
	p.rainLevel.Store(int32(levelForRate(mmPerHour)))
}

// levelForRate maps a rain rate (mm/hour) to the 0-4 severity scale
// pricing.CalculateRainFee expects, using standard light/moderate/heavy/
// violent rain-rate bands (mm/h).
func levelForRate(mmPerHour float64) int {
	switch {
	case mmPerHour <= 0:
		return 0
	case mmPerHour <= 2.5:
		return 1
	case mmPerHour <= 7.6:
		return 2
	case mmPerHour <= 15:
		return 3
	default:
		return 4
	}
}
