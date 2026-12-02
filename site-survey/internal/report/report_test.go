package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cec406/Projects/site-survey/internal/survey"
)

func TestHTML(t *testing.T) {
	r := survey.Report{Schema: "site-survey/v1", Redacted: true, Outcome: "warning", Results: []survey.Result{{ID: "safe", Name: `<script>alert("x")</script>`, Status: "fail", Detail: "synthetic failure"}}}
	var b bytes.Buffer
	if err := Write(&b, "html", r); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	if strings.Contains(s, "<script>") || !strings.Contains(s, "&lt;script&gt;") || !strings.Contains(s, "synthetic failure") || strings.Contains(s, "Target:") {
		t.Fatal(s)
	}
	if strings.Contains(s, "127.0.0.1") {
		t.Fatal("fabricated target")
	}
}

func TestHTMLResponsiveAccessibleTable(t *testing.T) {
	longID := strings.Repeat("identifier", 20)
	longTarget := "https://service.example/" + strings.Repeat("path", 40) + "<path>"
	r := survey.Report{Schema: "site-survey/v1", Outcome: "blocked", Results: []survey.Result{{ID: longID, Name: `<check>`, Required: true, Type: "http", Timeout: "2s", Status: "fail", Detail: `Observation <unsafe> & needs attention`, Target: longTarget}}}
	var b bytes.Buffer
	if err := Write(&b, "html", r); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	for _, want := range []string{
		`name="viewport" content="width=device-width,initial-scale=1"`,
		`table{border-collapse:collapse;width:100%;min-width:44rem}`,
		`@media (max-width:48rem){`, `table,caption,tbody,tr,td{display:block}`, `table{min-width:0}`,
		`thead{position:absolute;width:1px;height:1px`, `clip-path:inset(50%)`,
		`td::before{content:attr(data-label);display:block`, `overflow-wrap:anywhere`, `word-break:break-word`,
		`<table role="table">`, `<caption id="results-caption">Check results</caption>`,
		`<th role="columnheader" id="col-check" scope="col">Check</th>`, `<th role="columnheader" id="col-importance" scope="col">Importance</th>`, `<th role="columnheader" id="col-result" scope="col">Result</th>`, `<th role="columnheader" id="col-observation" scope="col">Observation</th>`,
		`<td role="cell" headers="col-check" data-label="Check">`, `<td role="cell" headers="col-importance" data-label="Importance">`, `<td role="cell" headers="col-result" data-label="Result" class="fail">`, `<td role="cell" headers="col-observation" data-label="Observation">`,
		`&lt;check&gt;`, longID, `Required`, `fail`, `Observation &lt;unsafe&gt; &amp; needs attention`, strings.Repeat("path", 40) + `&lt;path&gt;`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, forbidden := range []string{`<check>`, `<unsafe>`, `<path>`, `<script`, `<link `, `display:none`, `visibility:hidden`, `scroll the results table`} {
		if strings.Contains(s, forbidden) {
			t.Errorf("unsafe or external markup: %s", forbidden)
		}
	}
}
