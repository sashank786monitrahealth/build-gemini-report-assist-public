package server

import (
	"context"
	"testing"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/voice"
)

// Natural mode, with the model replaced by scripted events.
func TestNaturalSpeechStreamsAndIsCutWhenUnapproved(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.VoiceMode = "natural" })
	var got []msg
	c, err := a.s.startCall(context.Background(), "DEMO-100245", "9000000000000001", "en", func(m msg) { got = append(got, m) })
	if err != nil {
		t.Fatal(err)
	}
	defer c.end("test", "")
	fake := &fakeLive{}
	c.mu.Lock()
	c.live = fake
	c.mu.Unlock()
	since := func(n int, kind string) (out []msg) {
		for _, m := range got[n:] {
			if m["type"] == kind {
				out = append(out, m)
			}
		}
		return out
	}
	clinicalLine := func(n int) bool {
		for _, m := range since(n, "line") {
			if m["key"] == "clinical" && m["voice"] == "device" {
				return true
			}
		}
		return false
	}

	// Audio is streamed as soon as there is a transcript to screen, not before.
	n := len(got)
	c.PatientTranscript("8 June my heart was beating fast", true)
	r := c.FindEntries(voice.FindArgs{})
	if r.Say == "" {
		t.Fatal(r)
	}
	c.ModelAudio(make([]byte, 4800))
	if len(since(n, "speech")) != 0 {
		t.Fatal("audio played before any transcript")
	}
	c.ModelTranscript("Sure, I can see two entries on 8 June. ", false)
	c.ModelAudio(make([]byte, 4800))
	if len(since(n, "speech")) != 2 {
		t.Fatal("expected streamed audio", got[n:])
	}
	c.TurnComplete()
	if len(since(n, "speechend")) != 1 || len(since(n, "line")) != 0 {
		t.Fatal("Gemini alone should have spoken", got[n:])
	}

	// A clinical question: Gemini is muted and the application speaks.
	n = len(got)
	c.PatientTranscript("Was this AF?", true)
	c.ModelAudio(make([]byte, 4800))
	c.ModelTranscript("Well, ", false)
	c.TurnComplete()
	if !clinicalLine(n) || len(since(n, "speech")) != 0 {
		t.Fatal("clinical reply must come only from the application", got[n:])
	}

	if r := c.FindEntries(voice.FindArgs{Day: 9}); r.Say != "" || !c.muted {
		t.Fatal("a tool call must not unmute Gemini after a clinical question", r)
	}

	// Unapproved wording in Gemini's own speech is cut and routed to clinical review.
	n = len(got)
	c.PatientTranscript("the evening one please", true)
	c.ModelAudio(make([]byte, 4800))
	c.ModelTranscript("The evening one. ", false)
	c.ModelTranscript("Don't worry, it looks normal.", false)
	c.ModelAudio(make([]byte, 4800))
	if len(since(n, "speechcut")) != 1 || !clinicalLine(n) || len(since(n, "speech")) != 1 {
		t.Fatal("unapproved speech was not cut", got[n:])
	}
	if d := c.engine.Draft(); d == nil || d.RuleID != "CX-ROUTE-02" {
		t.Fatal("cut speech should leave a clinical review draft", d)
	}
}
