package journal

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeCreate(t *testing.T) {
	zone := time.FixedZone("field", -7*60*60)
	input := CreateInput{
		ClientEventID: "  field-001  ", Timestamp: time.Date(2026, 10, 14, 7, 30, 0, 0, zone),
		Site: "  Ridge Relay 4  ", Author: "  Caleb Clark ", Category: " HANDOFF ",
		Summary: "  Shift complete  ", Details: "  Context preserved.\n",
	}
	got, err := NormalizeCreate(input)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientEventID != "field-001" || got.Site != "Ridge Relay 4" || got.Author != "Caleb Clark" || got.Category != CategoryHandoff || got.Summary != "Shift complete" || got.Details != "Context preserved." {
		t.Fatalf("normalization = %+v", got)
	}
	wantTime := input.Timestamp.UTC()
	if !got.Timestamp.Equal(wantTime) || got.Timestamp.Location() != time.UTC {
		t.Fatalf("timestamp = %v, want %v", got.Timestamp, wantTime)
	}
	if fingerprint(got) != fingerprint(got) {
		t.Fatal("fingerprint is not deterministic")
	}
}

func TestNormalizeCreateValidation(t *testing.T) {
	valid := testInput("valid-001")
	tests := []struct {
		name   string
		mutate func(*CreateInput)
		want   string
	}{
		{"missing ID", func(in *CreateInput) { in.ClientEventID = " " }, "client_event_id is required"},
		{"ID with slash", func(in *CreateInput) { in.ClientEventID = "site/001" }, "client_event_id must"},
		{"ID starts with punctuation", func(in *CreateInput) { in.ClientEventID = "-site" }, "client_event_id must"},
		{"long ID", func(in *CreateInput) { in.ClientEventID = strings.Repeat("a", 129) }, "client_event_id must"},
		{"missing timestamp", func(in *CreateInput) { in.Timestamp = time.Time{} }, "timestamp is required"},
		{"missing site", func(in *CreateInput) { in.Site = "\n" }, "site is required"},
		{"long site", func(in *CreateInput) { in.Site = strings.Repeat("s", 121) }, "site must"},
		{"missing author", func(in *CreateInput) { in.Author = "" }, "author is required"},
		{"long author", func(in *CreateInput) { in.Author = strings.Repeat("a", 121) }, "author must"},
		{"bad category", func(in *CreateInput) { in.Category = "alert" }, "category must"},
		{"missing summary", func(in *CreateInput) { in.Summary = "" }, "summary is required"},
		{"long summary", func(in *CreateInput) { in.Summary = strings.Repeat("x", 241) }, "summary must"},
		{"long details", func(in *CreateInput) { in.Details = strings.Repeat("x", 16385) }, "details must"},
		{"invalid UTF-8", func(in *CreateInput) { in.Details = string([]byte{0xff}) }, "details must"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := valid
			test.mutate(&input)
			if _, err := NormalizeCreate(input); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want text %q", err, test.want)
			}
		})
	}
}

func TestNormalizeCreateAcceptsEveryCategoryAndUnicodeLimit(t *testing.T) {
	for _, category := range []string{CategoryNote, CategoryIssue, CategoryMaintenance, CategoryHandoff} {
		input := testInput("category-" + category)
		input.Category = category
		input.Summary = strings.Repeat("界", 240)
		if _, err := NormalizeCreate(input); err != nil {
			t.Errorf("category %q with 240 runes: %v", category, err)
		}
	}
}
