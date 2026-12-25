package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestFillEmptyKeepsRawJSONAndValues(t *testing.T) {
	type inner struct{ L []string }
	type outer struct {
		Raw  json.RawMessage
		M    map[string]inner
		P    *inner
		Keep []int
	}
	o := withEmptyLists(outer{M: map[string]inner{"a": {}}, P: &inner{}, Keep: []int{1}})
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"Raw":null`) {
		t.Errorf("raw JSON filled: %s", b)
	}
	if o.M["a"].L == nil || o.P.L == nil || !reflect.DeepEqual(o.Keep, []int{1}) {
		t.Errorf("not filled or changed: %+v", o)
	}
}
