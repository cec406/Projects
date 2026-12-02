// Package cot parses a deliberately small, safe subset of Cursor-on-Target XML.
package cot

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/model"
)

const DefaultMaxEventBytes = 256 * 1024

// Parser accepts event/point attributes and ignores unknown XML detail content.
// It does not resolve external entities or schemas.
type Parser struct {
	MaxBytes int
}

type xmlEvent struct {
	XMLName xml.Name   `xml:"event"`
	UID     string     `xml:"uid,attr"`
	Type    string     `xml:"type,attr"`
	Time    string     `xml:"time,attr"`
	Start   string     `xml:"start,attr"`
	Stale   string     `xml:"stale,attr"`
	Points  []xmlPoint `xml:"point"`
}

type xmlPoint struct {
	XMLName xml.Name `xml:"point"`
	Lat     string   `xml:"lat,attr"`
	Lon     string   `xml:"lon,attr"`
	HAE     string   `xml:"hae,attr"`
}

// Parse parses exactly one event. XML directives and DTD-like declarations are
// rejected even though encoding/xml does not fetch external entities.
func (p Parser) Parse(data []byte) (model.Event, error) {
	var event model.Event
	max := p.MaxBytes
	if max <= 0 {
		max = DefaultMaxEventBytes
	}
	if len(data) == 0 {
		return event, fmt.Errorf("empty CoT event")
	}
	if len(data) > max {
		return event, fmt.Errorf("CoT event exceeds %d bytes", max)
	}
	lower := bytes.ToLower(data)
	if bytes.Contains(lower, []byte("<!doctype")) || bytes.Contains(lower, []byte("<!entity")) {
		return event, fmt.Errorf("DTD and entity declarations are not accepted")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	var raw xmlEvent
	if err := decoder.Decode(&raw); err != nil {
		return event, fmt.Errorf("parse CoT XML: %w", err)
	}
	// Decode permits trailing whitespace only; check for concatenated events and
	// trailing non-XML garbage explicitly.
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return event, fmt.Errorf("parse trailing XML: %w", err)
		}
		switch t := token.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return event, fmt.Errorf("unexpected trailing character data")
			}
		case xml.Comment:
			// Harmless trailing comments are accepted.
		default:
			return event, fmt.Errorf("exactly one CoT event is required")
		}
	}
	if len(raw.Points) != 1 {
		return event, fmt.Errorf("exactly one direct point element is required")
	}
	point := raw.Points[0]
	parsedTime, err := parseTime("time", raw.Time)
	if err != nil {
		return event, err
	}
	start, err := parseTime("start", raw.Start)
	if err != nil {
		return event, err
	}
	stale, err := parseTime("stale", raw.Stale)
	if err != nil {
		return event, err
	}
	lat, err := parseFloat("lat", point.Lat)
	if err != nil {
		return event, err
	}
	lon, err := parseFloat("lon", point.Lon)
	if err != nil {
		return event, err
	}
	hae, err := parseFloat("hae", point.HAE)
	if err != nil {
		return event, err
	}
	event = model.Event{
		UID: raw.UID, Type: raw.Type, Time: parsedTime, Start: start, Stale: stale,
		Latitude: lat, Longitude: lon, HAE: hae,
		Source: model.Source{Protocol: "synthetic"},
	}
	if err := event.Normalize(); err != nil {
		return model.Event{}, fmt.Errorf("validate CoT event: %w", err)
	}
	return event, nil
}

func parseTime(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, fmt.Errorf("%s is required", name)
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be RFC3339: %w", name, err)
	}
	return t, nil
}

func parseFloat(name, value string) (float64, error) {
	if value == "" {
		return 0, fmt.Errorf("point %s is required", name)
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("point %s must be numeric: %w", name, err)
	}
	return f, nil
}

// SyntheticEvent returns a safe position/heartbeat event for demonstrations.
// Callers normally overwrite ReceivedAt and Source at ingestion.
func SyntheticEvent(uid string, lat, lon, hae float64, now time.Time) model.Event {
	now = now.UTC().Truncate(time.Millisecond)
	return model.Event{
		UID: uid, Type: "a-f-G-U-C", Time: now, Start: now, Stale: now.Add(2 * time.Minute),
		Latitude: lat, Longitude: lon, HAE: hae,
		Source: model.Source{Protocol: "synthetic"}, State: "pending",
	}
}
