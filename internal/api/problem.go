package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// Errors are RFC 9457 problem documents with a stable machine code: type is
// "urn:easymanager:problem:<code>" and code repeats <code>. Clients match on
// code (or type), never on title or detail, which are for people and may
// change. Every error the API returns carries one: a handler names the
// condition with problem(); anything else gets the generic code of its
// HTTP status (problemCodeOf).

// ProblemTypePrefix prefixes every problem type URN.
const ProblemTypePrefix = "urn:easymanager:problem:"

// ProblemDetails is the API's error body (application/problem+json).
type ProblemDetails struct {
	Type   string              `json:"type" doc:"Stable URN of the condition: urn:easymanager:problem:<code>" example:"urn:easymanager:problem:service_account.exists"`
	Code   string              `json:"code" doc:"The condition's stable code (type without its prefix). Match on this, never on title or detail" example:"service_account.exists"`
	Title  string              `json:"title,omitempty" doc:"Short, human-readable summary (the HTTP status text)" example:"Conflict"`
	Status int                 `json:"status,omitempty" doc:"HTTP status code" example:"409"`
	Detail string              `json:"detail,omitempty" doc:"Human-readable explanation; wording may change" example:"a user or service account has that name"`
	Errors []*huma.ErrorDetail `json:"errors,omitempty" doc:"Field-level details: location is a JSON path into the request (body.roles[0])"`
	// RetryAfter is also sent as the Retry-After header.
	RetryAfter int `json:"retry_after,omitempty" doc:"Seconds to wait before retrying (also sent as the Retry-After header)" example:"30"`

	headers http.Header
}

func (p *ProblemDetails) Error() string { return p.Detail }

// GetStatus is the HTTP status (huma.StatusError).
func (p *ProblemDetails) GetStatus() int { return p.Status }

// ContentType serves problems as application/problem+json.
func (p *ProblemDetails) ContentType(ct string) string {
	if ct == "application/json" {
		return "application/problem+json"
	}
	if ct == "application/cbor" {
		return "application/problem+cbor"
	}
	return ct
}

// Add appends a field detail (huma's request validation uses it).
func (p *ProblemDetails) Add(err error) {
	if c, ok := err.(huma.ErrorDetailer); ok {
		p.Errors = append(p.Errors, c.ErrorDetail())
		return
	}
	p.Errors = append(p.Errors, &huma.ErrorDetail{Message: err.Error()})
}

// GetHeaders carries Retry-After (huma.HeadersError).
func (p *ProblemDetails) GetHeaders() http.Header {
	if p.headers == nil {
		p.headers = http.Header{}
	}
	if p.RetryAfter > 0 && p.headers.Get("Retry-After") == "" {
		p.headers.Set("Retry-After", strconv.Itoa(p.RetryAfter))
	}
	return p.headers
}

// problemCodeOf is the generic code of an HTTP status.
func problemCodeOf(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthenticated"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusNotAcceptable:
		return "not_acceptable"
	case http.StatusConflict:
		return "conflict"
	case http.StatusGone:
		return "gone"
	case http.StatusPreconditionFailed:
		return "precondition_failed"
	case http.StatusRequestEntityTooLarge:
		return "too_large"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusUnprocessableEntity:
		return "invalid"
	case http.StatusPreconditionRequired:
		return "precondition_required"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusBadGateway:
		return "agent_error"
	case http.StatusServiceUnavailable:
		return "unavailable"
	case http.StatusGatewayTimeout:
		return "timeout"
	}
	if status >= 500 {
		return "internal"
	}
	return "error"
}

// problem is an error with a stable code. errs are field details
// (huma.ErrorDetail) or plain errors.
func problem(status int, code, detail string, errs ...error) *ProblemDetails {
	if code == "" {
		code = problemCodeOf(status)
	}
	p := &ProblemDetails{Type: ProblemTypePrefix + code, Code: code, Title: http.StatusText(status), Status: status, Detail: detail}
	for _, e := range errs {
		if e != nil {
			p.Add(e)
		}
	}
	return p
}

// withRetryAfter sets the Retry-After seconds of a problem.
func withRetryAfter(p *ProblemDetails, seconds int) *ProblemDetails {
	p.RetryAfter = seconds
	return p
}

func init() {
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		return problem(status, "", msg, errs...)
	}
}

// writeProblem writes a problem outside huma (middleware).
func writeProblem(w http.ResponseWriter, p *ProblemDetails) {
	for k, v := range p.GetHeaders() {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	b := new(strings.Builder)
	_ = jsonEncode(b, p)
	_, _ = w.Write([]byte(b.String()))
}

func jsonEncode(w *strings.Builder, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
