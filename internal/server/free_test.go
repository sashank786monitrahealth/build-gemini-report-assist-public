package server

import (
	"context"
	"sync"
	"testing"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/safety"
	"upbeat-report-assist/internal/voice"
)

type fakeTTS struct{}

func (fakeTTS) Cached(string) ([]byte, bool)                  { return []byte{1, 0}, true }
func (fakeTTS) Fetch(context.Context, string) ([]byte, error) { return []byte{1, 0}, nil }

// Wording the word list does not know is resolved from the diary, and the
// application's own messages use the single Gemini voice.
func TestOwnWordsAndOneVoice(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.VoiceMode = "natural" })
	a.s.tts = fakeTTS{}
	var mu sync.Mutex
	var got []msg
	c, err := a.s.startCall(context.Background(), "DEMO-100245", "9000000000000001", "en", func(m msg) { mu.Lock(); got = append(got, m); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	defer c.end("test", "")
	c.mu.Lock()
	c.live = &fakeLive{}
	c.mu.Unlock()

	c.PatientTranscript("it happened while I was going up to my flat", true)
	r := c.FindEntries(voice.FindArgs{SymptomSay: "going up"})
	if len(r.Diary) != 4 || r.Say != "" {
		t.Fatal("Gemini should be given the diary", r)
	}
	if r = c.OfferEntries(voice.OfferArgs{Numbers: []int{1, 99}}); r.Say == "" || len(c.engine.Candidates()) != 1 {
		t.Fatal(r)
	}
	if c.engine.Selected() != nil {
		t.Fatal("offering must not select")
	}
	c.ChooseEntry(voice.ChooseArgs{Number: 1})
	if c.engine.Selected() != nil {
		t.Fatal("the patient has not confirmed yet")
	}
	c.PatientTranscript("that is the one", true)
	c.ChooseEntry(voice.ChooseArgs{Number: 1})
	if s := c.engine.Selected(); s == nil || s.Words != "Racing heart while climbing stairs" {
		t.Fatal("not selected", s)
	}

	c.PatientTranscript("Was this AF?", true)
	mu.Lock()
	defer mu.Unlock()
	spoken := ""
	for _, m := range got {
		if m["key"] == "clinical" {
			spoken, _ = m["id"].(string)
			if m["text"] != safety.Line("clinical", "en") {
				t.Fatal("clinical wording changed")
			}
		}
		if m["type"] == "voice" && m["id"] == spoken && m["voice"] == "gemini" {
			return
		}
	}
	t.Fatal("clinical message should use the Gemini voice")
}

func TestSymptomKindFromModel(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.VoiceMode = "natural" })
	c, err := a.s.startCall(context.Background(), "DEMO-100245", "9000000000000001", "en", func(msg) {})
	if err != nil {
		t.Fatal(err)
	}
	defer c.end("test", "")
	c.PatientTranscript("the whole room was going round", true)
	c.FindEntries(voice.FindArgs{SymptomKind: "dizzy"})
	if list := c.engine.Candidates(); len(list) != 1 || list[0].Words != "Dizzy while standing up" {
		t.Fatal(list)
	}
}
