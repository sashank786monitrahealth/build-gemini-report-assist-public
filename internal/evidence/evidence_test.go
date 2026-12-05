package evidence

import (
	"context"
	"errors"
	"testing"
)

const (
	rental, template = "DEMO-100245", "9000000000000001"
)

func repo(t *testing.T) *Repo {
	r, err := NewFixtures()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOnlyDiaryRowsAndExactIDs(t *testing.T) {
	e, err := repo(t).Entries(context.Background(), rental, template)
	if err != nil || len(e) != 4 {
		t.Fatal(len(e), err)
	}
	if e[1].EpisodeID != "1780931052000000" || e[1].LocalTime != "Mon 8 Jun 2026, 8:34:12 PM IST" {
		t.Fatal(e[1].EpisodeID, e[1].LocalTime)
	}
}

func TestAmbiguousRequestGivesCandidates(t *testing.T) {
	r := repo(t)
	e, _ := r.Entries(context.Background(), rental, template)
	got := Search(e, r.Glossary.Parse("June 8 na naaku gunde fast ga kottukundi"))
	if len(got) != 2 {
		t.Fatalf("want two plausible entries, got %d", len(got))
	}
	got = Search(e, r.Glossary.Parse("June 8 sayantram gunde fast ga undi"))
	if len(got) != 1 || got[0].At.Hour() != 20 {
		t.Fatalf("evening: %+v", got)
	}
	got = Search(e, r.Glossary.Parse("జూన్ 8 సాయంత్రం గుండె వేగంగా కొట్టుకుంది"))
	if len(got) != 1 {
		t.Fatalf("telugu script: %d", len(got))
	}
}

func TestCorrectionLastPartWins(t *testing.T) {
	g := repo(t).Glossary
	if p := g.Parse("no, not morning, evening").DayPart; p != "evening" {
		t.Fatal(p)
	}
	if p := g.Parse("udayam kaadu, sayantram").DayPart; p != "evening" {
		t.Fatal(p)
	}
}

func TestMissingStripAndCrossSessionRejected(t *testing.T) {
	r, ctx := repo(t), context.Background()
	e, _ := r.Entries(ctx, rental, template)
	if e[2].HasStrip {
		t.Fatal("third entry must have no strip")
	}
	if _, err := r.Strip(ctx, rental, template, e[2].EpisodeID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	other, _ := r.Entries(ctx, "DEMO-100251", "9000000000000002")
	if _, err := r.Strip(ctx, rental, template, other[0].EpisodeID); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-session strip must be rejected", err)
	}
	if _, err := r.Report(ctx, rental, "9000000000000002"); !errors.Is(err, ErrNotFound) {
		t.Fatal("mismatched template must be rejected", err)
	}
	if _, err := r.Entries(ctx, "../x", template); err == nil {
		t.Fatal("path input must be rejected")
	}
}
