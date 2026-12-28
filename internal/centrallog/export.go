package centrallog

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// exportLine is the JSON-lines record of an export (one object per line).
type exportLine struct {
	ID       string            `json:"id"`
	Time     string            `json:"time"`
	Received string            `json:"received"`
	Product  string            `json:"product"`
	Node     string            `json:"node,omitempty"`
	Host     string            `json:"host"`
	Function string            `json:"function,omitempty"`
	Unit     string            `json:"unit,omitempty"`
	Priority int               `json:"priority"`
	Severity string            `json:"severity"`
	Message  string            `json:"message"`
	Fields   map[string]string `json:"fields,omitempty"`
}

type exportEncoder struct {
	w      io.Writer
	format string
	enc    *json.Encoder
}

func newExportEncoder(w io.Writer, format string) (*exportEncoder, error) {
	e := &exportEncoder{w: w, format: format}
	switch format {
	case FormatJSONL:
		e.enc = json.NewEncoder(w)
		e.enc.SetEscapeHTML(false)
	case FormatSyslog:
	default:
		return nil, fmt.Errorf("unknown format %q: use jsonl or syslog", format)
	}
	return e, nil
}

func (x *exportEncoder) write(e *Entry) error {
	if x.format == FormatJSONL {
		return x.enc.Encode(exportLine{ID: e.ID, Time: e.Time.UTC().Format(time.RFC3339Nano), Received: e.Received.UTC().Format(time.RFC3339Nano),
			Product: e.Product, Node: e.Node, Host: e.Host, Function: e.Function, Unit: e.Unit, Priority: e.Priority,
			Severity: SeverityName(e.Priority), Message: e.Message, Fields: e.Fields})
	}
	_, err := io.WriteString(x.w, SyslogLine(e))
	return err
}

// SyslogLine formats an entry as one RFC 5424 line (its own host, unit,
// pid and function; the product and node as structured data), line breaks
// in the message escaped.
func SyslogLine(e *Entry) string {
	o := msgOptions{Format: MsgRFC5424, Facility: -1, MaxMessage: 1 << 20}
	c := *e
	c.Message = strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(e.Message)
	return string(o.Encode(&c)) + "\n"
}

// ExportExt is the file extension of an export format.
func ExportExt(format string) string {
	if format == FormatJSONL {
		return "jsonl"
	}
	return "log"
}
