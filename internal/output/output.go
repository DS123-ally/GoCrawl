// Package output streams crawl results to a file and the terminal.
package output

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/DS123-ally/GoCrawl/internal/models"
)

// Encoder writes results sequentially. Close finalizes the file format.
type Encoder struct {
	file        io.Writer
	terminal    *json.Encoder
	format      string
	csv         *csv.Writer
	table       *tabwriter.Writer
	includeText bool
	first       bool
	closed      bool
	err         error
}

func New(file, terminal io.Writer, format string) (*Encoder, error) {
	return NewWithOptions(file, terminal, format, false)
}

func NewWithOptions(file, terminal io.Writer, format string, includeText bool) (*Encoder, error) {
	e := &Encoder{file: file, format: format, includeText: includeText, first: true}
	if terminal != nil && format != "table" {
		e.terminal = json.NewEncoder(terminal)
	}
	switch format {
	case "jsonl":
	case "json":
		_, e.err = io.WriteString(file, "[")
	case "csv":
		e.csv = csv.NewWriter(file)
		headers := []string{"url", "depth", "status", "title", "links", "redirect_url", "error", "fetched_at", "attempts", "fetch_time_ms"}
		if includeText {
			headers = append(headers, "text")
		}
		e.err = e.csv.Write(headers)
		e.csv.Flush()
		if e.err == nil {
			e.err = e.csv.Error()
		}
	case "table":
		dest := file
		if terminal != nil {
			dest = io.MultiWriter(file, terminal)
		}
		e.table = tabwriter.NewWriter(dest, 0, 0, 2, ' ', 0)
		header := "DEPTH\tSTATUS\tATTEMPTS\tTIME_MS\tLINKS\tURL\tTITLE\tERROR"
		sep := "-----\t------\t--------\t-------\t-----\t---\t-----\t-----"
		if includeText {
			header += "\tTEXT"
			sep += "\t----"
		}
		_, e.err = fmt.Fprintf(e.table, "%s\n%s\n", header, sep)
	default:
		return nil, fmt.Errorf("unsupported output format %q", format)
	}
	return e, e.err
}

// Encode retains the JSON encoder interface used by the scheduler.
func (e *Encoder) Encode(value any) error {
	if e.closed {
		return fmt.Errorf("output is closed")
	}
	if e.err != nil {
		return e.err
	}
	result, ok := value.(models.Result)
	if !ok {
		return fmt.Errorf("expected a crawl result")
	}
	if e.table != nil {
		status := "-"
		if result.Status != 0 {
			status = strconv.Itoa(result.Status)
		}
		line := fmt.Sprintf("%d\t%s\t%d\t%.1f\t%d\t%s\t%s\t%s",
			result.Depth,
			status,
			result.Attempts,
			result.FetchTimeMS,
			len(result.Links),
			sanitizeTableCell(result.URL, 0),
			sanitizeTableCell(result.Title, 50),
			sanitizeTableCell(result.Error, 60),
		)
		if e.includeText {
			line += "\t" + sanitizeTableCell(result.Text, 60)
		}
		_, e.err = fmt.Fprintln(e.table, line)
	} else if e.csv != nil {
		links, err := json.Marshal(result.Links)
		if err != nil {
			return err
		}
		var fetchedAt string
		if !result.FetchedAt.IsZero() {
			fetchedAt = result.FetchedAt.UTC().Format(time.RFC3339Nano)
		}
		row := []string{result.URL, strconv.Itoa(result.Depth), strconv.Itoa(result.Status), result.Title, string(links), result.RedirectURL, result.Error, fetchedAt,
			strconv.Itoa(result.Attempts), strconv.FormatFloat(result.FetchTimeMS, 'f', -1, 64)}
		if e.includeText {
			row = append(row, result.Text)
		}
		e.err = e.csv.Write(row)
		e.csv.Flush()
		if e.err == nil {
			e.err = e.csv.Error()
		}
	} else {
		body, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if e.format == "json" && !e.first {
			body = append([]byte(",\n"), body...)
		}
		if e.format == "jsonl" {
			body = append(body, '\n')
		}
		_, e.err = e.file.Write(body)
	}
	if e.err != nil {
		return e.err
	}
	e.first = false
	if e.terminal != nil {
		return e.terminal.Encode(result)
	}
	return nil
}

// Close is idempotent and leaves empty JSON output as a valid array.
func (e *Encoder) Close() error {
	if e.closed {
		return e.err
	}
	e.closed = true
	if e.err == nil && e.format == "json" {
		_, e.err = io.WriteString(e.file, "]\n")
	}
	if e.err == nil && e.table != nil {
		e.err = e.table.Flush()
	}
	return e.err
}

func sanitizeTableCell(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
