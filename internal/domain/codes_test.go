package domain

import (
	"encoding/json"
	"testing"

	"github.com/shanja-glinka/breans-speech/contract"
)

func TestErrorsMatchContract(t *testing.T) {
	var doc struct{ Errors []Error }
	if err := json.Unmarshal([]byte(contract.Errors), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Errors) != len(errorsByCode) {
		t.Fatal("regenerate the closed error list")
	}
	seen := map[Code]bool{}
	for _, e := range doc.Errors {
		if seen[e.Code] || errorsByCode[e.Code] != e {
			t.Errorf("contract mismatch for %s", e.Code)
		}
		seen[e.Code] = true
	}
}
