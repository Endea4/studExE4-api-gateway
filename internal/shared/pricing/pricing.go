package pricing

import "math"

type PriceConfig struct {
	BaseFare       float64
	PerKmRate      float64
	MinFare        float64
	ServiceFeeRate float64
	AvgSpeedKmH    float64
}

func DefaultConfig() PriceConfig {
	return PriceConfig{
		BaseFare:       5000,
		PerKmRate:      2000,
		MinFare:        8000,
		ServiceFeeRate: 0.10,
		AvgSpeedKmH:    25.0,
	}
}

var ServiceConfigs = map[string]PriceConfig{
	"anjem": {
		BaseFare:       5000,
		PerKmRate:      2000,
		MinFare:        8000,
		ServiceFeeRate: 0.10,
		AvgSpeedKmH:    25.0,
	},
	"jastip": {
		BaseFare:       7000,
		PerKmRate:      2500,
		MinFare:        10000,
		ServiceFeeRate: 0.10,
		AvgSpeedKmH:    20.0,
	},
}

func GetConfig(serviceType string) PriceConfig {
	if cfg, ok := ServiceConfigs[serviceType]; ok {
		return cfg
	}
	return DefaultConfig()
}

func CalculateDistance(lat1, lng1, lat2, lng2 float64) float64 {
	const R = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180.0
	dLng := (lng2 - lng1) * math.Pi / 180.0
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180.0)*math.Cos(lat2*math.Pi/180.0)*
			math.Sin(dLng/2)*math.Sin(dLng/2)
	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func CalculatePrice(cfg PriceConfig, distanceKm float64) PriceBreakdown {
	distanceKm = math.Max(distanceKm, 0)
	subtotal := cfg.BaseFare + (distanceKm * cfg.PerKmRate)
	if subtotal < cfg.MinFare {
		subtotal = cfg.MinFare
	}
	serviceFee := math.Round(subtotal * cfg.ServiceFeeRate)
	total := subtotal + serviceFee

	return PriceBreakdown{
		BaseFare:       cfg.BaseFare,
		DistanceKm:    math.Round(distanceKm*100) / 100,
		PerKmRate:      cfg.PerKmRate,
		Subtotal:       math.Round(subtotal),
		ServiceFee:     math.Round(serviceFee),
		Total:          math.Round(total),
		DriverPayout:   math.Round(subtotal),
		EstimatedMin:   ETA(cfg, distanceKm),
	}
}

func ETA(cfg PriceConfig, distanceKm float64) int {
	if cfg.AvgSpeedKmH <= 0 {
		cfg.AvgSpeedKmH = 25.0
	}
	minutes := (distanceKm / cfg.AvgSpeedKmH) * 60
	return int(math.Max(math.Round(minutes), 1))
}

type PriceBreakdown struct {
	BaseFare     float64 `json:"base_fare"`
	DistanceKm   float64 `json:"distance_km"`
	PerKmRate    float64 `json:"per_km_rate"`
	Subtotal     float64 `json:"subtotal"`
	ServiceFee   float64 `json:"service_fee"`
	RainFee      float64 `json:"rain_fee,omitempty"`
	NightFee     float64 `json:"night_fee,omitempty"`
	Total        float64 `json:"total"`
	DriverPayout float64 `json:"driver_payout"`
	EstimatedMin int     `json:"estimated_min"`
}

// --- Geofencing/distance-based fee (see design doc "Formula Kalkulator
// Fee"), replacing the flat base-fare + per-km + service-fee model above.
// Kept in the same file/package since both read CalculateDistance and
// return PriceBreakdown; callers switch to CalculateFee to opt in.

// Zone is a named point with a radius (meters) used to decide whether a
// trip qualifies for the short-range Price List formula.
type Zone struct {
	Name    string
	Lat     float64
	Lng     float64
	RadiusM float64
}

// Zones seeds the two example locations named in the design doc. UNS's
// coordinate was supplied directly; Stasiun Jebres's was sourced from
// Wikipedia (https://en.wikipedia.org/wiki/Solo_Jebres_railway_station) —
// both should be checked against an actual map pin before this gates real
// pricing in production. Radii (2000m / 1000m) are as specified in the doc.
var Zones = []Zone{
	{Name: "UNS", Lat: -7.5599250, Lng: 110.8566472, RadiusM: 2000},
	{Name: "StasiunJebres", Lat: -7.56194, Lng: 110.83917, RadiusM: 1000},
}

func inAnyZone(lat, lng float64) bool {
	for _, z := range Zones {
		if CalculateDistance(lat, lng, z.Lat, z.Lng)*1000 <= z.RadiusM {
			return true
		}
	}
	return false
}

// UsesPriceList reports whether both pickup and dropoff fall inside a
// registered zone: IF pickup IN zone AND dropoff IN zone THEN Price List,
// ELSE Jarak Jauh.
func UsesPriceList(pickupLat, pickupLng, destLat, destLng float64) bool {
	return inAnyZone(pickupLat, pickupLng) && inAnyZone(destLat, destLng)
}

// calculatePriceListFee: short-range, zone-restricted. <=2km uses the raw
// (unrounded) km; >2km rounds to the nearest km before tiering.
func calculatePriceListFee(km float64) float64 {
	if km <= 2 {
		return 5000
	}
	rounded := math.Round(km)
	if km <= 5 {
		return 6000 + ((rounded - 2) * 1500)
	}
	return 11000 + ((rounded - 5) * 2000)
}

// calculateJarakJauhFee: long-range, no radius cap, purely distance-based.
func calculateJarakJauhFee(km float64) float64 {
	return ((math.Round(km) * 2) + 1) * 1000
}

// CalculateBaseFee picks the Price List or Jarak Jauh formula per the zone
// check and returns the resulting base fee.
func CalculateBaseFee(pickupLat, pickupLng, destLat, destLng, km float64) float64 {
	if UsesPriceList(pickupLat, pickupLng, destLat, destLng) {
		return calculatePriceListFee(km)
	}
	return calculateJarakJauhFee(km)
}

var rainFeeByLevel = map[int]float64{0: 0, 1: 1000, 2: 2000, 3: 3000, 4: 4000}

// CalculateRainFee maps a 0-4 rain severity level to its surcharge.
// Invalid levels (outside 0-4) are treated as 0 (no surcharge).
func CalculateRainFee(level int) float64 {
	return rainFeeByLevel[level]
}

// CalculateNightFee applies a flat surcharge for local time in [23:00,
// 04:00), using 24h hour-of-day.
func CalculateNightFee(hour int) float64 {
	if hour >= 23 || hour < 4 {
		return 1000
	}
	return 0
}

// PlatformFeeRate is the platform's cut of the total fee for the new
// geofencing/distance-based formula (0 = drivers keep 100%, today's
// default). The design doc specifies no cut, but it's expected to become
// configurable later — kept as a package var rather than hardcoded into
// CalculateFee so changing it doesn't require touching the calculation.
var PlatformFeeRate float64 = 0

// CalculateFee computes the new geofencing/distance-based total:
// totalFee = baseFee + rainFee + nightFee, then splits it via
// PlatformFeeRate into ServiceFee (platform's cut) and DriverPayout
// (the rest). rainLevel is 0-4; hour is 24h local time.
func CalculateFee(pickupLat, pickupLng, destLat, destLng float64, rainLevel, hour int) PriceBreakdown {
	km := CalculateDistance(pickupLat, pickupLng, destLat, destLng)
	base := CalculateBaseFee(pickupLat, pickupLng, destLat, destLng, km)
	rain := CalculateRainFee(rainLevel)
	night := CalculateNightFee(hour)
	total := base + rain + night
	serviceFee := math.Round(total * PlatformFeeRate)
	driverPayout := total - serviceFee

	return PriceBreakdown{
		BaseFare:     base,
		DistanceKm:   math.Round(km*100) / 100,
		RainFee:      rain,
		NightFee:     night,
		ServiceFee:   serviceFee,
		Total:        total,
		DriverPayout: driverPayout,
		EstimatedMin: ETA(DefaultConfig(), km),
	}
}
