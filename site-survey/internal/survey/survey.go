// Package survey validates explicit assessment plans and runs probes independently
// of presentation and network implementations.
package survey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Plan struct {
	Checks []Check `json:"checks"`
}
type Check struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Type     string `json:"type"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	URL      string `json:"url,omitempty"`
	Timeout  string `json:"timeout"`
	MinDays  int    `json:"min_days,omitempty"`
}

// UnmarshalJSON requires an explicit importance decision for every check.
func (c *Check) UnmarshalJSON(data []byte) error {
	type alias Check
	var raw struct {
		*alias
		Required *bool `json:"required"`
	}
	raw.alias = (*alias)(c)
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return err
	}
	if raw.Required == nil {
		return errors.New("required must be explicitly true or false")
	}
	c.Required = *raw.Required
	return nil
}

type Result struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Type     string `json:"type"`
	Timeout  string `json:"timeout"`
	MinDays  *int   `json:"min_days,omitempty"`
	Target   string `json:"target,omitempty"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
}
type Report struct {
	Schema   string   `json:"schema"`
	Redacted bool     `json:"redacted"`
	Outcome  string   `json:"outcome"`
	Results  []Result `json:"results"`
}
type Prober interface {
	Probe(context.Context, Check) (bool, string)
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Parse rejects unknown fields and trailing values, then validates before any I/O.
func Parse(r io.Reader) (Plan, error) {
	var p Plan
	data, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil {
		return p, errors.New("could not read plan")
	}
	if len(data) > 1<<20 {
		return p, errors.New("plan exceeds 1 MiB")
	}
	if err := checkJSONKeys(bytes.NewReader(data)); err != nil {
		if errors.Is(err, errDuplicateKey) {
			return p, fmt.Errorf("invalid JSON plan: %w", errDuplicateKey)
		}
		return p, errors.New("invalid JSON plan: malformed, trailing data, or excessive nesting")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, errors.New("invalid JSON plan: malformed, unknown field, or wrong field type")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return p, errors.New("invalid JSON plan: trailing data")
	}
	return p, Validate(p)
}
func Validate(p Plan) error {
	if len(p.Checks) == 0 || len(p.Checks) > 256 {
		return errors.New("plan must contain 1–256 checks")
	}
	seen := map[string]bool{}
	for i, c := range p.Checks {
		fail := func(s string) error { return fmt.Errorf("check %d: %s", i+1, s) }
		if !idPattern.MatchString(c.ID) || seen[c.ID] {
			return fail("id must be unique and contain only letters, digits, dot, dash or underscore (max 64)")
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Name) == "" || len(c.Name) > 160 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 {
			return fail("name must be 1–160 characters on one line")
		}
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d < 10*time.Millisecond || d > 30*time.Second {
			return fail("timeout must be between 10ms and 30s")
		}
		if c.MinDays < 0 || c.MinDays > 3650 || (c.Type != "cert" && c.MinDays != 0) {
			return fail("min_days is only allowed for cert, between 0 and 3650")
		}
		switch c.Type {
		case "dns":
			if !validHost(c.Host) || c.Port != 0 || c.URL != "" {
				return fail("dns requires one explicit host and no port or URL")
			}
		case "tcp", "cert":
			if !validHost(c.Host) || c.Port < 1 || c.Port > 65535 || c.URL != "" {
				return fail("tcp/cert requires one explicit host and port")
			}
		case "http":
			if c.Host != "" || c.Port != 0 || !validURL(c.URL) {
				return fail("http requires an explicit http(s) URL without credentials, query, or fragment")
			}
		default:
			return fail("type must be dns, tcp, http, or cert")
		}
	}
	return nil
}
func validHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " /\\@?#*[]%\t\r\n") {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast() && !ip.Equal(net.IPv4bcast)
	}
	// Reject range notation, malformed IPs, and single-label names.
	if strings.Contains(h, ":") || !strings.Contains(h, ".") || strings.HasSuffix(h, ".") || strings.HasPrefix(h, ".") {
		return false
	}
	labels := strings.Split(h, ".")
	allNumeric := true
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
			if r < '0' || r > '9' {
				allNumeric = false
			}
		}
	}
	return !allNumeric
}
func validURL(s string) bool {
	if len(s) > 2048 {
		return false
	}
	u, e := url.Parse(s)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || !validHost(u.Hostname()) {
		return false
	}
	if u.Port() != "" {
		n, e := strconv.Atoi(u.Port())
		if e != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return u.Host != "" && !strings.ContainsAny(s, "\r\n\t")
}
func target(c Check) string {
	switch c.Type {
	case "dns":
		return c.Host
	case "tcp", "cert":
		return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	default:
		return c.URL
	}
}

// Run bounds active probes and stores results in plan order, even on cancellation.
func Run(ctx context.Context, p Plan, prober Prober, concurrency int, redact bool) Report {
	results := make([]Result, len(p.Checks))
	jobs := make(chan int)
	var wg sync.WaitGroup
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > len(p.Checks) {
		concurrency = len(p.Checks)
	}
	for n := 0; n < concurrency; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				c := p.Checks[i]
				r := Result{ID: c.ID, Name: c.Name, Required: c.Required, Type: c.Type, Timeout: c.Timeout, Status: "fail"}
				if c.Type == "cert" {
					days := c.MinDays
					r.MinDays = &days
				}
				if !redact {
					r.Target = target(c)
				}
				if ctx.Err() != nil {
					r.Detail = "Assessment cancelled before check completed; rerun when ready."
				} else {
					d, _ := time.ParseDuration(c.Timeout)
					checkCtx, cancel := context.WithTimeout(ctx, d)
					ok, detail := prober.Probe(checkCtx, c)
					if checkCtx.Err() != nil {
						ok = false
						detail = "Check timed out or was cancelled; verify reachability and retry."
					}
					cancel()
					if ok {
						r.Status = "pass"
					}
					r.Detail = detail
				}
				results[i] = r
			}
		}()
	}
	for i := range p.Checks {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	outcome := "pass"
	for _, r := range results {
		if r.Status != "pass" {
			if r.Required {
				outcome = "blocked"
				break
			}
			outcome = "warning"
		}
	}
	return Report{Schema: "site-survey/v1", Redacted: redact, Outcome: outcome, Results: results}
}

// ExitCode distinguishes operational findings from invalid invocation.
func ExitCode(outcome string) int {
	switch outcome {
	case "pass":
		return 0
	case "warning":
		return 1
	case "blocked":
		return 2
	default:
		return 3
	}
}
