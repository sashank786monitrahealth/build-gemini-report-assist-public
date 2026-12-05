package checker

import (
	"testing"

	"upbeat-report-assist/internal/records"
)

func TestAgentCannotAddInterpretationOrRelax(t *testing.T) {
	base := records.Review{Complete: false, Missing: []string{"confirmed diary entry"}}
	r, _, err := merge(base, `{"complete":true,"missing":[],"note":"This looks like atrial fibrillation."}`, 0)
	if err != nil || r.Complete || r.Note != "" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, _, err := merge(base, "not json", 0); err == nil {
		t.Fatal("expected error")
	}
}
