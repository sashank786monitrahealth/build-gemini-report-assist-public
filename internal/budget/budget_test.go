package budget

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/genai"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/store"
)

func cfg(t *testing.T) config.Config {
	c, err := config.Parse(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAppLimit(t *testing.T) {
	c := cfg(t)
	c.AppBudgetUSD = 1.5
	st, ctx := store.NewLocal(t.TempDir()), context.Background()
	l := NewLedger(st, c)
	a, err := l.Reserve(ctx, "a")
	if err != nil || a != 1 {
		t.Fatal(a, err)
	}
	b, err := l.Reserve(ctx, "b")
	if err != nil || b != 0.5 {
		t.Fatal("second call only gets what is left", b, err)
	}
	if _, err := l.Reserve(ctx, "c"); !errors.Is(err, ErrExhausted) {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, "a", 0.2); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, "b", 0.3); err != nil {
		t.Fatal(err)
	}
	s, _ := NewLedger(st, c).Status(ctx) // survives restart
	if s.SpentUSD != 0.5 || s.RemainingUSD != 1.0 {
		t.Fatalf("%+v", s)
	}
}

func TestMeter(t *testing.T) {
	m := NewMeter(cfg(t))
	m.AudioIn(32000 * 60)
	before, _, _ := m.Totals()
	if before < 0.005 || before > 0.007 {
		t.Fatal(before)
	}
	m.Usage(&genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1_000_000,
		PromptTokensDetails: []*genai.ModalityTokenCount{{Modality: genai.MediaModalityAudio, TokenCount: 1_000_000}}})
	if after, in, _ := m.Totals(); after != 3 || in != 1_000_000 {
		t.Fatal(after, in)
	}
}
