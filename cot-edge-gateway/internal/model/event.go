// Package model defines the transport-independent synthetic event model.
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	MinHAE = -12000.0 // metres, below the Dead Sea and known bathymetry
	MaxHAE = 100000.0 // metres, above controlled airspace but bounded for telemetry
)

var (
	uidPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	typePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Source describes the edge input, not the origin of the real-world observation.
type Source struct {
	Protocol string `json:"protocol"`
	Peer     string `json:"peer,omitempty"`
}

// Event is the normalized, documented gateway representation. Times are UTC.
// ID identifies UID+type+time, so a changed position with that identity is a
// conflict rather than a new event. Source and ReceivedAt do not affect the ID.
type Event struct {
	ID         string    `json:"id"`
	UID        string    `json:"uid"`
	Type       string    `json:"type"`
	Time       time.Time `json:"time"`
	Start      time.Time `json:"start"`
	Stale      time.Time `json:"stale"`
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	HAE        float64   `json:"hae"`
	ReceivedAt time.Time `json:"received_at"`
	Source     Source    `json:"source"`
	State      string    `json:"state"` // pending or delivered (best-effort upstream acknowledgement)
}

// Normalize validates the event, canonicalizes times, and assigns its stable ID.
func (e *Event) Normalize() error {
	e.UID = strings.TrimSpace(e.UID)
	e.Type = strings.TrimSpace(e.Type)
	if !uidPattern.MatchString(e.UID) {
		return fmt.Errorf("uid must be 1-128 safe ASCII characters")
	}
	if !typePattern.MatchString(e.Type) {
		return fmt.Errorf("type must be 1-128 safe ASCII characters")
	}
	for name, t := range map[string]time.Time{"time": e.Time, "start": e.Start, "stale": e.Stale} {
		if t.IsZero() {
			return fmt.Errorf("%s is required", name)
		}
		if t.Year() < 2000 {
			return fmt.Errorf("%s must be year 2000 or later", name)
		}
	}
	e.Time = e.Time.UTC()
	e.Start = e.Start.UTC()
	e.Stale = e.Stale.UTC()
	if e.Start.After(e.Time) {
		return fmt.Errorf("start must not be after time")
	}
	if !e.Stale.After(e.Time) {
		return fmt.Errorf("stale must be after time")
	}
	if math.IsNaN(e.Latitude) || math.IsInf(e.Latitude, 0) || e.Latitude < -90 || e.Latitude > 90 {
		return fmt.Errorf("latitude must be finite and within [-90,90]")
	}
	if math.IsNaN(e.Longitude) || math.IsInf(e.Longitude, 0) || e.Longitude < -180 || e.Longitude > 180 {
		return fmt.Errorf("longitude must be finite and within [-180,180]")
	}
	if math.IsNaN(e.HAE) || math.IsInf(e.HAE, 0) || e.HAE < MinHAE || e.HAE > MaxHAE {
		return fmt.Errorf("hae must be finite and within [%g,%g] metres", MinHAE, MaxHAE)
	}
	if e.Source.Protocol != "tcp" && e.Source.Protocol != "udp" && e.Source.Protocol != "synthetic" {
		return fmt.Errorf("source protocol must be tcp, udp, or synthetic")
	}
	e.ID = DedupID(e.UID, e.Type, e.Time)
	if e.State == "" {
		e.State = "pending"
	}
	if e.State != "pending" && e.State != "delivered" {
		return fmt.Errorf("invalid event state %q", e.State)
	}
	return nil
}

// DedupID intentionally excludes location and stale. Receivers can therefore
// detect conflicting duplicates instead of silently accepting two observations.
func DedupID(uid, eventType string, eventTime time.Time) string {
	h := sha256.Sum256([]byte(uid + "\x00" + eventType + "\x00" + eventTime.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h[:])
}

// CanonicalPayload returns the fields used for exact duplicate comparison.
func (e Event) CanonicalPayload() string {
	return strings.Join([]string{
		e.UID, e.Type,
		e.Time.UTC().Format(time.RFC3339Nano),
		e.Start.UTC().Format(time.RFC3339Nano),
		e.Stale.UTC().Format(time.RFC3339Nano),
		strconv.FormatFloat(e.Latitude, 'g', -1, 64),
		strconv.FormatFloat(e.Longitude, 'g', -1, 64),
		strconv.FormatFloat(e.HAE, 'g', -1, 64),
	}, "\x00")
}

// EqualPayload is appropriate for duplicate detection, not for comparing
// operational metadata such as source peer or receive time.
func (e Event) EqualPayload(other Event) bool {
	return e.ID == other.ID && e.CanonicalPayload() == other.CanonicalPayload()
}

// Clone returns an independent event value. It is intentionally small and
// contains no maps, slices, or pointers.
func (e Event) Clone() Event { return e }

// MarshalCanonical is used only to make accidental payload changes visible in
// diagnostics; the dedup ID itself remains stable across formatting changes.
func (e Event) MarshalCanonical() ([]byte, error) {
	return json.Marshal(struct {
		UID, Type, Time, Start, Stale string
		Lat, Lon, HAE                 float64
	}{e.UID, e.Type, e.Time.Format(time.RFC3339Nano), e.Start.Format(time.RFC3339Nano), e.Stale.Format(time.RFC3339Nano), e.Latitude, e.Longitude, e.HAE})
}
