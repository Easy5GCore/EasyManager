package api

import (
	"encoding/json"
	"testing"
)

// The web client (openapi-fetch) sends an array query parameter as the
// parameter repeated (identity=a&identity=b). Huma reads only the first
// occurrence, split at commas, unless the parameter is declared with
// explode (a filter would then use the first value alone).
func TestArrayQueryParamsExplode(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []struct {
				Name    string `json:"name"`
				In      string `json:"in"`
				Explode *bool  `json:"explode"`
				Schema  struct {
					Type string `json:"type"`
				} `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	n := 0
	for path, ops := range spec.Paths {
		for method, op := range ops {
			for _, p := range op.Parameters {
				if p.In != "query" || p.Schema.Type != "array" {
					continue
				}
				n++
				if p.Explode == nil || !*p.Explode {
					t.Errorf("%s %s (%s): array query parameter %q is not explode", method, path, op.OperationID, p.Name)
				}
			}
		}
	}
	if n == 0 {
		t.Log("no array query parameters yet; this guards the ones handlers add")
	}
}
