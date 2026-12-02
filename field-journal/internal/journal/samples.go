package journal

import "time"

// Samples returns deterministic, explicitly synthetic field observations. The
// stable IDs make seeding safe to repeat after an interrupted handoff.
func Samples() []CreateInput {
	at := func(value string) time.Time {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			panic(err)
		}
		return parsed
	}
	return []CreateInput{
		{
			ClientEventID: "demo-ridge-001", Timestamp: at("2026-10-14T06:40:00Z"),
			Site: "Ridge Relay 4", Author: "Caleb Clark", Category: CategoryHandoff,
			Summary: "Night shift handoff: primary link stable",
			Details: "Primary microwave link held above -61 dBm overnight. Generator has 18 hours of fuel. Watch the battery temperature after sunrise; no active alarms.",
		},
		{
			ClientEventID: "demo-ridge-002", Timestamp: at("2026-10-14T07:15:00Z"),
			Site: "Ridge Relay 4", Author: "Caleb Clark", Category: CategoryIssue,
			Summary: "Backup radio shows intermittent receive noise",
			Details: "Observed three five-minute noise bursts on backup channel B. Pattern does not match generator starts. Capture a spectrum trace before replacing hardware.",
		},
		{
			ClientEventID: "demo-ridge-003", Timestamp: at("2026-10-14T08:05:00Z"),
			Site: "Ridge Relay 4", Author: "M. Okafor", Category: CategoryMaintenance,
			Summary: "Cleaned and reseated backup RF feeder",
			Details: "Disconnected backup feeder, inspected both connectors, cleaned light oxidation, and reseated to marked torque. Weather seal replaced as preventive maintenance.",
		},
		{
			ClientEventID: "demo-ridge-004", Timestamp: at("2026-10-14T08:30:00Z"),
			Site: "Ridge Relay 4", Author: "M. Okafor", Category: CategoryNote,
			Summary: "Receive noise cleared after feeder service",
			Details: "Backup channel B remained clean through a 20-minute observation window. Signal and noise floor match the commissioning baseline.",
		},
		{
			ClientEventID: "demo-depot-001", Timestamp: at("2026-10-14T09:10:00Z"),
			Site: "North Depot", Author: "Caleb Clark", Category: CategoryMaintenance,
			Summary: "Offline controller cache verified",
			Details: "Removed upstream connectivity and verified that the local controller retained its operating queue. All 24 queued records replayed once after reconnection; no duplicates observed.",
		},
		{
			ClientEventID: "demo-depot-002", Timestamp: at("2026-10-14T10:25:00Z"),
			Site: "North Depot", Author: "J. Rivera", Category: CategoryHandoff,
			Summary: "Spares inventory and next visit",
			Details: "Two sealed RF connectors and one 48 V supply remain in bin C3. Next visit should include a 30-minute battery discharge check. Site access is arranged through the depot duty officer.",
		},
	}
}

// Seed inserts the synthetic sample set and resolves the repaired issue. It is
// safe to invoke repeatedly on the same journal.
func Seed(store *Store) ([]Entry, error) {
	inputs := Samples()
	entries := make([]Entry, 0, len(inputs))
	for _, input := range inputs {
		entry, _, err := store.Create(input)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	resolved, err := store.Resolve("demo-ridge-002", time.Date(2026, 10, 14, 8, 35, 0, 0, time.UTC))
	if err != nil {
		return nil, err
	}
	entries[1] = resolved
	resolved, err = store.Resolve("demo-depot-001", time.Date(2026, 10, 14, 9, 20, 0, 0, time.UTC))
	if err != nil {
		return nil, err
	}
	entries[4] = resolved
	return entries, nil
}
