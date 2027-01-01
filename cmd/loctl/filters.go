// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

const (
	filterOutputTable = "table"
	filterOutputJSON  = "json"
	filterOutputCSV   = "csv"

	filterRedirectNote = `loctl: filters: note: wrote default "table" format (redirected file extension is not detected); ` +
		`mismatching the actual output format and file extension (e.g. .csv or .json) may cause parse or display errors. ` +
		`Pass -o csv or -o json to match.`
)

// filterOutputFormats is the single source of truth for accepted -o/--output
// values. To add a format, add a constant here, add a case in renderFilters,
// and update help, docs, and tests.
var filterOutputFormats = []string{
	filterOutputTable,
	filterOutputJSON,
	filterOutputCSV,
}

var filterTextHeader = []string{"Name", "UIName", "Service", "Type", "Flags", "Extensions"}

var serviceAliases = map[string]string{
	"writer":  "com.sun.star.text.TextDocument",
	"calc":    "com.sun.star.sheet.SpreadsheetDocument",
	"sheet":   "com.sun.star.sheet.SpreadsheetDocument",
	"impress": "com.sun.star.presentation.PresentationDocument",
	"draw":    "com.sun.star.drawing.DrawingDocument",
}

type filterQuery struct {
	name           []string
	service        []string
	ext            []string
	importOnly     bool
	exportOnly     bool
	defaultOnly    bool
	output         string
	outputExplicit bool
}

type filterJSONItem struct {
	Name            string   `json:"Name"`
	UIName          string   `json:"UIName"`
	DocumentService string   `json:"DocumentService"`
	Type            string   `json:"Type"`
	Import          bool     `json:"Import"`
	Export          bool     `json:"Export"`
	Default         bool     `json:"Default"`
	Extensions      []string `json:"Extensions"`
}

// filtersUsage renders the structured help for the filters subcommand.
func filtersUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  loctl filters [flags]

Aliases:
  capabilities

Flags:
  -n, --name LIST            comma-separated case-insensitive substrings matched against Name or UIName
                             (OR within flag; unlike convert -n which takes an exact FilterName)
  -s, --service LIST         comma-separated document services; aliases writer, calc, sheet, impress, draw
                             match the exact UNO service, other values match substring (OR within flag)
  -x, --ext LIST             comma-separated extensions or normalized Type values (leading '.' allowed,
                             e.g. .pdf; exact match after normalization; -e is global --endpoint)
  -i, --import               include only import-capable filters (=false disables the filter, does not negate)
  -E, --export               include only export-capable filters (=false disables the filter, does not negate)
  -d, --default              include only filters with LibreOffice's DEFAULT flag (native ODF formats like
                             writer8/calc8, not pdf/docx export defaults; =false disables, does not negate)
  -o, --output FORMAT        output format: table|json|csv (default "table")
  -h, --help                 help for filters

List available import/export filters.

Examples:
  # Filter by document category and export direction (-s/-E short for --service/--export)
  loctl filters --service writer --export
  loctl filters -s writer -E

  # Find filters by name fragment (-n) or extension (-x)
  loctl filters -n pdf -E
  loctl filters -x .html -s writer

  # Save JSON or CSV to a file (format is chosen by -o, not the filename)
  loctl filters -o json > filter.json
  loctl filters -o csv > filters.csv
  loctl filters -E -o json | jq -r '.[].Name'

Notes:
  Global flags such as -e/--endpoint and -t/--timeout must precede the
  subcommand (e.g. 'loctl --remote -e 127.0.0.1:2002 filters'). By default the CLI
  starts a local LibreOffice; -e/--endpoint only applies with --remote, so
  extension filtering uses -x/--ext rather than -e.

  Multiple flags combine with AND; comma-separated values within a flag combine
  with OR. Stdout emits only the selected format data (chosen solely by -o, never
  by redirection filename), while runtime, match counts, and output format are
  written to stderr (with a note when redirecting to a file without -o).
  Zero matches still exit 0.

  Official filter names (use with convert/batch -n/--filter; here -n/--name matches substrings):
    https://help.libreoffice.org/latest/en-US/text/shared/guide/convertfilters.html
`)
}

// cmdFilters implements `filters` (alias `capabilities`): query, filter, and
// render the runtime Filter capability table.
func cmdFilters(ctx context.Context, args []string, cfg func() []loconvert.Option) int {
	q, status, ok := parseFilterArgs(args)
	if !ok {
		return status
	}

	cmdCtx, cancel := defaultCtx(ctx)
	defer cancel()

	c, err := newConverter(cmdCtx, cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer closeConverter(c)

	caps, err := c.Capabilities(cmdCtx)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: filters: %v\n", err)
		return exitFailed
	}

	if caps == nil {
		_, _ = fmt.Fprintln(os.Stderr, "loctl: filters: empty capabilities snapshot")
		return exitFailed
	}

	matched := filterViews(caps.Filters, q)
	if err := writeFiltersOutput(os.Stdout, q.output, matched); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: filters: write output: %v\n", err)
		return exitFailed
	}

	_, _ = fmt.Fprintf(os.Stderr, "loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters, format %s\n",
		caps.ProductName, caps.Version, caps.Endpoint, len(matched), len(caps.Filters), q.output)

	if !q.outputExplicit && isRegularFile(os.Stdout) {
		_, _ = fmt.Fprintln(os.Stderr, filterRedirectNote)
	}

	return exitOK
}

func parseFilterArgs(args []string) (filterQuery, int, bool) {
	fs := flag.NewFlagSet("filters", flag.ContinueOnError)
	fs.Usage = filtersUsage

	var (
		nameRaw    string
		serviceRaw string
		extRaw     string
		outputRaw  = filterOutputTable
		q          filterQuery
	)

	fs.StringVar(&nameRaw, "name", "", "filter Name or UIName substring (comma-separated)")
	fs.StringVar(&nameRaw, "n", "", "filter Name or UIName substring (shorthand)")
	fs.StringVar(&serviceRaw, "service", "", "document service alias or substring (comma-separated)")
	fs.StringVar(&serviceRaw, "s", "", "document service alias or substring (shorthand)")
	fs.StringVar(&extRaw, "ext", "", "file extension or normalized Type (comma-separated)")
	fs.StringVar(&extRaw, "x", "", "file extension or normalized Type (shorthand)")
	fs.BoolVar(&q.importOnly, "import", false, "include only import-capable filters")
	fs.BoolVar(&q.importOnly, "i", false, "include only import-capable filters (shorthand)")
	fs.BoolVar(&q.exportOnly, "export", false, "include only export-capable filters")
	fs.BoolVar(&q.exportOnly, "E", false, "include only export-capable filters (shorthand)")
	fs.BoolVar(&q.defaultOnly, "default", false, "include only filters with LibreOffice DEFAULT flag (native ODF formats)")
	fs.BoolVar(&q.defaultOnly, "d", false, "include only filters with LibreOffice DEFAULT flag (shorthand)")
	fs.StringVar(&outputRaw, "output", filterOutputTable, "output format: table|json|csv")
	fs.StringVar(&outputRaw, "o", filterOutputTable, "output format (shorthand)")

	if status, ok := parseFlags(fs, args); !ok {
		return q, status, false
	}

	if fs.NArg() > 0 {
		failUsage("filters accepts no arguments, got %q", fs.Arg(0))
		filtersUsage()

		return q, exitUsage, false
	}

	format := normalizeFilterTerm(outputRaw)
	if !slices.Contains(filterOutputFormats, format) {
		return q, failUsage("filters: invalid --output %q (want table, json, or csv)", outputRaw), false
	}

	q.output = format

	visited := make(map[string]bool)

	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	q.outputExplicit = visited["output"] || visited["o"]

	var err error
	if q.name, err = splitFilterTerms(nameRaw, visited["name"] || visited["n"], normalizeFilterTerm, "name"); err != nil {
		return q, failUsage("%v", err), false
	}

	if q.service, err = splitFilterTerms(serviceRaw, visited["service"] || visited["s"], normalizeFilterTerm, "service"); err != nil {
		return q, failUsage("%v", err), false
	}

	if q.ext, err = splitFilterTerms(extRaw, visited["ext"] || visited["x"], uno.NormalizeFormat, "ext"); err != nil {
		return q, failUsage("%v", err), false
	}

	return q, exitOK, true
}

func normalizeFilterTerm(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func splitFilterTerms(raw string, explicit bool, clean func(string) string, canonical string) ([]string, error) {
	var terms []string

	for seg := range strings.SplitSeq(raw, ",") {
		if cleaned := clean(seg); cleaned != "" && !slices.Contains(terms, cleaned) {
			terms = append(terms, cleaned)
		}
	}

	if explicit && len(terms) == 0 {
		return nil, fmt.Errorf("filters: --%s value must not be empty", canonical)
	}

	return terms, nil
}

func filterViews(filters []loconvert.FilterView, q filterQuery) []loconvert.FilterView {
	out := make([]loconvert.FilterView, 0, len(filters))
	for _, f := range filters {
		if q.importOnly && !f.Import || q.exportOnly && !f.Export || q.defaultOnly && !f.Default {
			continue
		}

		if len(q.name) > 0 {
			nameLower := strings.ToLower(f.Name)
			uiLower := strings.ToLower(f.UIName)

			if !slices.ContainsFunc(q.name, func(term string) bool {
				return strings.Contains(nameLower, term) || strings.Contains(uiLower, term)
			}) {
				continue
			}
		}

		if len(q.service) > 0 {
			var svcLower string

			if !slices.ContainsFunc(q.service, func(term string) bool {
				if canonical, ok := serviceAliases[term]; ok {
					return f.DocumentService == canonical
				}

				if svcLower == "" && f.DocumentService != "" {
					svcLower = strings.ToLower(f.DocumentService)
				}

				return strings.Contains(svcLower, term)
			}) {
				continue
			}
		}

		if len(q.ext) > 0 &&
			!slices.Contains(q.ext, uno.NormalizeFormat(f.Type)) &&
			!slices.ContainsFunc(f.Extensions, func(ext string) bool {
				return slices.Contains(q.ext, uno.NormalizeFormat(ext))
			}) {
			continue
		}

		out = append(out, f)
	}

	return out
}

func writeFiltersOutput(w io.Writer, format string, filters []loconvert.FilterView) error {
	var buf bytes.Buffer
	if err := renderFilters(format, &buf, filters); err != nil {
		return err
	}

	data := buf.Bytes()

	n, err := w.Write(data)
	if err != nil {
		return err
	}

	if n != len(data) {
		return io.ErrShortWrite
	}

	return nil
}

func renderFilters(format string, w io.Writer, filters []loconvert.FilterView) error {
	switch format {
	case filterOutputTable:
		tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
		if _, err := io.WriteString(tw, strings.Join(filterTextHeader, "\t")+"\n"); err != nil {
			return err
		}

		for _, f := range filters {
			if _, err := io.WriteString(tw, strings.Join(filterRow(f), "\t")+"\n"); err != nil {
				return err
			}
		}

		return tw.Flush()
	case filterOutputCSV:
		cw := csv.NewWriter(w)
		if err := cw.Write(filterTextHeader); err != nil {
			return err
		}

		for _, f := range filters {
			if err := cw.Write(filterRow(f)); err != nil {
				return err
			}
		}

		cw.Flush()

		return cw.Error()
	case filterOutputJSON:
		items := make([]filterJSONItem, 0, len(filters))
		for _, f := range filters {
			exts := f.Extensions
			if exts == nil {
				exts = []string{}
			}

			items = append(items, filterJSONItem{
				Name:            f.Name,
				UIName:          f.UIName,
				DocumentService: f.DocumentService,
				Type:            f.Type,
				Import:          f.Import,
				Export:          f.Export,
				Default:         f.Default,
				Extensions:      exts,
			})
		}

		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")

		return enc.Encode(items)
	default:
		return fmt.Errorf("unsupported filters output format %q", format)
	}
}

func filterRow(f loconvert.FilterView) []string {
	return []string{
		f.Name,
		f.UIName,
		f.DocumentService,
		f.Type,
		filterFlags(f),
		strings.Join(f.Extensions, ","),
	}
}

// filterFlags renders the capability bits as their official names.
func filterFlags(f loconvert.FilterView) string {
	names := make([]string, 0, 3)
	if f.Import {
		names = append(names, "IMPORT")
	}

	if f.Export {
		names = append(names, "EXPORT")
	}

	if f.Default {
		names = append(names, "DEFAULT")
	}
	return strings.Join(names, ",")
}

func isRegularFile(f *os.File) bool {
	if f == nil {
		return false
	}

	info, err := f.Stat()
	return err == nil && info.Mode().IsRegular()
}
