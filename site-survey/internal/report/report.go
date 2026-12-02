// Package report renders evidence without performing network I/O.
package report

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/cec406/Projects/site-survey/internal/survey"
)

func Write(w io.Writer, format string, r survey.Report) error {
	switch format {
	case "json":
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(r)
	case "text":
		if _, err := fmt.Fprintf(w, "Site Survey — %s (redacted: %t)\n", strings.ToUpper(r.Outcome), r.Redacted); err != nil {
			return err
		}
		for _, v := range r.Results {
			kind := "optional"
			if v.Required {
				kind = "required"
			}
			if _, err := fmt.Fprintf(w, "[%s] %s — %s (%s, %s)\n  %s\n", strings.ToUpper(v.Status), v.ID, v.Name, v.Type, kind, v.Detail); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "  Timeout: %s", v.Timeout); err != nil {
				return err
			}
			if v.MinDays != nil {
				if _, err := fmt.Fprintf(w, "; minimum certificate lifetime: %d days", *v.MinDays); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
			if v.Target != "" {
				if _, err := fmt.Fprintf(w, "  Target: %s\n", v.Target); err != nil {
					return err
				}
			}
		}
		return nil
	case "html":
		return page.Execute(w, r)
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}

var page = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Site Survey evidence</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:70rem;margin:2rem auto;padding:0 1rem;color:#152a35}
h1{margin-bottom:.2em}.meta{color:#405965}
table{border-collapse:collapse;width:100%;min-width:44rem}
caption{text-align:left;font-weight:bold;padding:.5rem 0}
th,td{text-align:left;vertical-align:top;border-bottom:1px solid #cdd9dc;padding:.7rem;overflow-wrap:anywhere}
th{background:#eaf1f2}code{overflow-wrap:anywhere;word-break:break-word}.pass{color:#11613e}.fail{color:#9a3030}small{color:#405965}
@media (max-width:48rem){
  table,caption,tbody,tr,td{display:block}
  table{min-width:0}
  thead{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);clip-path:inset(50%);white-space:nowrap;border:0}
  tbody tr{border:1px solid #cdd9dc;border-radius:.4rem;margin:0 0 1rem}
  td{min-width:0;border:0;border-bottom:1px solid #cdd9dc;padding:.6rem .8rem}
  td:last-child{border-bottom:0}
  td::before{content:attr(data-label);display:block;font-weight:700;color:#405965}
}
</style>
</head>
<body>
<h1>Site Survey evidence</h1>
<p><strong>Outcome: {{.Outcome}}</strong> · Redacted: {{.Redacted}} · Schema: {{.Schema}}</p>
<p class="meta">Point-in-time connectivity observations, not an authorization, security audit, or readiness guarantee.</p>
<table role="table">
<caption id="results-caption">Check results</caption>
<thead role="rowgroup"><tr role="row"><th role="columnheader" id="col-check" scope="col">Check</th><th role="columnheader" id="col-importance" scope="col">Importance</th><th role="columnheader" id="col-result" scope="col">Result</th><th role="columnheader" id="col-observation" scope="col">Observation</th></tr></thead>
<tbody role="rowgroup">{{range .Results}}<tr role="row"><td role="cell" headers="col-check" data-label="Check"><strong>{{.Name}}</strong><br><code>{{.ID}}</code> · {{.Type}}<br>Timeout: {{.Timeout}}{{if .MinDays}}<br>Minimum lifetime: {{.MinDays}} days{{end}}{{if .Target}}<br><code>{{.Target}}</code>{{end}}</td><td role="cell" headers="col-importance" data-label="Importance">{{if .Required}}Required{{else}}Optional{{end}}</td><td role="cell" headers="col-result" data-label="Result" class="{{.Status}}">{{.Status}}</td><td role="cell" headers="col-observation" data-label="Observation">{{.Detail}}</td></tr>{{end}}</tbody>
</table>
<p><small>Share only after reviewing the plan labels and report contents.</small></p>
</body></html>
`))
