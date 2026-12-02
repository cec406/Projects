// Site Survey checks explicitly authorized endpoints and renders handoff evidence.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/cec406/Projects/site-survey/internal/report"
	"github.com/cec406/Projects/site-survey/internal/survey"
)

const version = "1.0.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("site-survey", flag.ContinueOnError)
	fs.SetOutput(errOut)
	planPath := fs.String("plan", "", "path to explicit JSON plan (required)")
	format := fs.String("format", "text", "output format: text, json, or html")
	workers := fs.Int("concurrency", 4, "maximum concurrent checks (1–32)")
	targets := fs.Bool("include-targets", false, "include endpoints in output (sensitive; review before sharing)")
	ver := fs.Bool("version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Site Survey — authorized endpoint discovery and handoff evidence\n\nUsage: site-survey -plan plan.json [-format text|json|html] [options]\n\nOnly probes endpoints explicitly listed in the plan; no scanning.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 3
	}
	if *ver {
		fmt.Fprintln(out, "site-survey "+version)
		return 0
	}
	if fs.NArg() != 0 || *planPath == "" || *workers < 1 || *workers > 32 || (*format != "text" && *format != "json" && *format != "html") {
		fmt.Fprintln(errOut, "error: provide a plan, valid format and concurrency 1–32; see -help")
		return 3
	}
	f, err := os.Open(*planPath)
	if err != nil {
		fmt.Fprintln(errOut, "error: cannot open plan")
		return 3
	}
	defer f.Close()
	p, err := survey.Parse(f)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 3
	}
	r := survey.Run(ctx, p, survey.Network{}, *workers, !*targets)
	if err := report.Write(out, *format, r); err != nil {
		fmt.Fprintln(errOut, "error: cannot write report:", err)
		return 3
	}
	return survey.ExitCode(r.Outcome)
}
