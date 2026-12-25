package api

import (
	"encoding/json"
	"regexp"
	"testing"
)

// Every {name} in an operation's path must be a declared path parameter:
// Huma doesn't see a parameter declared in an unexported embedded struct,
// and the handler then gets an empty value (found on the routing
// endpoints, by the web client's types).
func TestPathParamsDeclared(t *testing.T) {
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Parameters  []struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\{([^}]+)\}`)
	for path, ops := range spec.Paths {
		for method, op := range ops {
			for _, m := range re.FindAllStringSubmatch(path, -1) {
				found := false
				for _, p := range op.Parameters {
					if p.In == "path" && p.Name == m[1] {
						found = true
					}
				}
				if !found {
					t.Errorf("%s %s (%s): {%s} is not a declared path parameter", method, path, op.OperationID, m[1])
				}
			}
		}
	}
}
