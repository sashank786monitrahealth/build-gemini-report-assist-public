// Package speech turns the application's own sentences into audio with a Gemini
// text-to-speech model, using the same named voice as the live conversation.
// The text is always written by the application. Audio is kept in storage, so each
// sentence is generated once.
package speech

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/store"
)

const rate = 24000

type Speaker struct {
	st    store.Store
	cfg   config.Config
	synth func(ctx context.Context, text string) (pcm []byte, usd float64, err error)
	spent func(ctx context.Context, usd float64) error

	mu  sync.Mutex
	mem map[string][]byte
}

// New returns nil when the app's own messages should use the browser voice.
func New(ctx context.Context, cfg config.Config, st store.Store, spent func(context.Context, float64) error) (*Speaker, error) {
	if cfg.Mode != "live" || cfg.TTSModel == "" || cfg.VoiceMode == "device" {
		return nil, nil
	}
	client, err := genai.NewClient(ctx, &genai.ClientConfig{Backend: genai.BackendVertexAI, Project: cfg.Project, Location: cfg.TTSLocation})
	if err != nil {
		return nil, fmt.Errorf("speech model: %w", err)
	}
	s := &Speaker{st: st, cfg: cfg, spent: spent, mem: map[string][]byte{}}
	s.synth = func(ctx context.Context, text string) ([]byte, float64, error) {
		r, err := client.Models.GenerateContent(ctx, cfg.TTSModel, genai.Text(text), &genai.GenerateContentConfig{
			ResponseModalities: []string{"AUDIO"},
			SpeechConfig:       &genai.SpeechConfig{VoiceConfig: &genai.VoiceConfig{Voice: cfg.VoiceName}},
		})
		if err != nil {
			return nil, 0, err
		}
		for _, c := range r.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				if p.InlineData == nil {
					continue
				}
				pcm, err := PCM(p.InlineData.Data, p.InlineData.MIMEType)
				if err != nil {
					return nil, 0, err
				}
				// Estimate: reported tokens, or 25 audio tokens per second.
				in, out := float64(len([]rune(text)))/3, float64(len(pcm))/(rate*2)*25
				if u := r.UsageMetadata; u != nil && u.CandidatesTokenCount > 0 {
					in, out = float64(u.PromptTokenCount), float64(u.CandidatesTokenCount)
				}
				return pcm, (in*cfg.PriceTTSIn + out*cfg.PriceTTSOut) / 1e6, nil
			}
		}
		return nil, 0, errors.New("no audio returned")
	}
	return s, nil
}

// PCM returns 16-bit 24 kHz mono samples from a WAV file or raw PCM reply.
func PCM(b []byte, mime string) ([]byte, error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		m := strings.ToLower(mime)
		if (strings.Contains(m, "l16") || strings.Contains(m, "pcm")) && strings.Contains(m, "24000") && len(b) > 0 {
			return b, nil
		}
		return nil, fmt.Errorf("unsupported audio %q", mime)
	}
	ok := false
	for at := 12; at+8 <= len(b); {
		id, n := string(b[at:at+4]), int(binary.LittleEndian.Uint32(b[at+4:at+8]))
		body := b[at+8:]
		if n >= 0 && n < len(body) {
			body = body[:n]
		}
		switch id {
		case "fmt ":
			ok = len(body) >= 16 && binary.LittleEndian.Uint16(body) == 1 && binary.LittleEndian.Uint16(body[2:]) == 1 &&
				binary.LittleEndian.Uint32(body[4:]) == rate && binary.LittleEndian.Uint16(body[14:]) == 16
		case "data":
			if !ok || len(body) == 0 {
				return nil, errors.New("audio is not 16-bit 24 kHz mono")
			}
			return body, nil
		}
		if n < 0 {
			break
		}
		at += 8 + n + n%2
	}
	return nil, errors.New("wav file has no audio")
}

func (s *Speaker) key(text string) string {
	h := sha256.Sum256([]byte(s.cfg.TTSModel + "|" + s.cfg.VoiceName + "|" + text))
	return hex.EncodeToString(h[:12])
}

// Cached returns audio that is already in memory, without waiting.
func (s *Speaker) Cached(text string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.mem[s.key(text)]
	return b, ok
}

// Fetch returns audio from memory or storage, generating it if needed.
func (s *Speaker) Fetch(ctx context.Context, text string) ([]byte, error) {
	if b, ok := s.Cached(text); ok {
		return b, nil
	}
	key := s.key(text)
	name := "tts/" + key + ".pcm"
	b, _, err := s.st.Get(ctx, name)
	if err != nil {
		var usd float64
		if b, usd, err = s.synth(ctx, text); err != nil {
			return nil, err
		}
		if err := s.spent(ctx, usd); err != nil {
			log.Printf("speech: could not record spend: %v", err)
		}
		if err := s.st.Put(ctx, name, "application/octet-stream", b, store.Any); err != nil {
			log.Printf("speech: could not keep audio: %v", err)
		}
	}
	s.mu.Lock()
	s.mem[key] = b
	s.mu.Unlock()
	return b, nil
}

// Prepare loads the fixed sentences ahead of calls, so none of them has to wait.
func (s *Speaker) Prepare(ctx context.Context, texts []string) {
	failed := 0
	for _, t := range texts {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err := s.Fetch(c, t)
		cancel()
		if err != nil {
			log.Printf("speech: could not prepare a message, the browser voice will be used for it: %v", err)
			if failed++; failed >= 3 {
				return // the model is probably unavailable
			}
		}
		if ctx.Err() != nil {
			return
		}
	}
	log.Printf("speech: fixed messages ready (%d failed)", failed)
}
