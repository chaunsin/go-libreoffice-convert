package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/converter"
)

func errorsAs(err error, target **converter.Error) bool {
	return errors.As(err, target)
}

// cmdConvert implements `convert SRC DST --format F [--filter N]`.
func cmdConvert(args []string, cfg func() []converter.Option) int {
	fs := flag.NewFlagSet("convert", flag.ContinueOnError)
	fs.Usage = func() {}
	format := fs.String("format", "", "target format (e.g. pdf)")
	filterName := fs.String("filter", "", "explicit internal Filter name")
	readOnly := fs.Bool("read-only", true, "load the source read-only")
	password := fs.String("password", "", "password for an encrypted source document")

	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	rest := fs.Args()
	if len(rest) != 2 {
		return failUsage("convert requires SRC DST")
	}

	if strings.TrimSpace(*format) == "" && strings.TrimSpace(*filterName) == "" {
		return failUsage("convert requires --format or --filter")
	}

	c, err := converter.New(cfg()...)
	if err != nil {
		return failUsage("configuration error: %v", err)
	}
	defer func() { _ = c.Close() }()

	res, err := c.Convert(defaultCtx(), converter.Request{
		Source:           rest[0],
		Destination:      rest[1],
		Format:           *format,
		FilterName:       *filterName,
		ReadOnly:         *readOnly,
		Password:         *password,
		AutoDetectFilter: true,
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "lo-convert: convert %s: %s: %v\n", res.Source, errorCode(err), err)

		if isRequestError(err) {
			return exitUsage
		}
		return exitFailed
	}

	_, _ = fmt.Fprintf(os.Stdout, "%s -> %s (%s, %d bytes)\n", res.Source, res.Destination, res.FilterName, res.Size)
	return exitOK
}

// isRequestError reports whether the exit code should be the argument/config
// code (1) instead of the conversion-failure code (2).
func isRequestError(err error) bool {
	var cerr *converter.Error
	return errorsAs(err, &cerr) && cerr.Code == converter.CodeInvalidRequest
}
