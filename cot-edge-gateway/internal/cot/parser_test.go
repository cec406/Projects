package cot

import (
	"strings"
	"testing"
)

const sample = `<event uid="SYNTH-1" type="a-f-G" time="2026-01-01T00:00:00Z" start="2026-01-01T00:00:00Z" stale="2026-01-01T00:01:00Z"><point lat="1" lon="2" hae="3"/></event>`

func TestParser(t *testing.T) {
	p := Parser{}
	if _, e := p.Parse([]byte(sample)); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{strings.Replace(sample, `lat="1"`, `lat="91"`, 1), strings.Replace(sample, `lon="2"`, `lon="NaN"`, 1), strings.Replace(sample, `hae="3"`, `hae="100001"`, 1), strings.Replace(sample, `uid="SYNTH-1"`, `uid=""`, 1), strings.Replace(sample, `stale="2026-01-01T00:01:00Z"`, `stale="2026-01-01T00:00:00Z"`, 1), sample + sample, strings.Replace(sample, `</event>`, `<point lat="1" lon="2" hae="3"/></event>`, 1), `<!DOCTYPE event>` + sample, `<event>`} {
		if _, e := p.Parse([]byte(s)); e == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
func BenchmarkParse(b *testing.B) {
	p := Parser{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, e := p.Parse([]byte(sample)); e != nil {
			b.Fatal(e)
		}
	}
}
