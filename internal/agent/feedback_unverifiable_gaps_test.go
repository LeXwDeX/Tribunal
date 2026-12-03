package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type unverifiableGapsFeedback struct{}

func (unverifiableGapsFeedback) Error() string { return "unverifiable_gaps[7] too long" }
func (unverifiableGapsFeedback) AgentValidationFeedback() (string, string) {
	return "unverifiable_gaps[7]", "range"
}

// The optional review field unverifiable_gaps (#670) is a code-owned contract
// field, so a rejected submit names it like evidence_gaps.
func TestValidationFeedbackNamesUnverifiableGaps(t *testing.T) {
	got := validationFeedback(unverifiableGapsFeedback{})
	if !strings.HasPrefix(got, "unverifiable_gaps[]: ") || strings.Contains(got, "7") {
		t.Fatalf("feedback = %q, want the field without the untrusted index", got)
	}
}

func TestValidationFeedbackNamesUnverifiableGapsTypeErrors(t *testing.T) {
	var out struct {
		UnverifiableGaps []string `json:"unverifiable_gaps"`
	}
	err := json.Unmarshal([]byte(`{"unverifiable_gaps":[1]}`), &out)
	if err == nil {
		t.Fatal("expected a type error")
	}
	got := validationFeedback(err)
	if !strings.HasPrefix(got, "unverifiable_gaps[]: ") {
		t.Fatalf("feedback = %q, want the unverifiable_gaps field", got)
	}
	if field := jsonTypeField("unverifiable_gaps", reflect.TypeOf("")); field != "unverifiable_gaps[0]" {
		t.Fatalf("jsonTypeField = %q, want unverifiable_gaps[0]", field)
	}
}
