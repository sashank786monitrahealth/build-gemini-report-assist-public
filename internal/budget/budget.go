// Package budget estimates model spend and enforces the per-call and total limits.
// These are estimates from reported token usage; the Google bill is authoritative.
package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/genai"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/store"
)

const object = "budget.json"

var ErrExhausted = errors.New("the demo spending limit has been reached")

type reservation struct {
	USD float64   `json:"usd"`
	At  time.Time `json:"at"`
}

type state struct {
	SpentUSD float64                `json:"spentUsd"`
	Reserved map[string]reservation `json:"reserved"`
}

type Status struct {
	LimitUSD     float64 `json:"limitUsd"`
	SpentUSD     float64 `json:"spentUsd"`
	ReservedUSD  float64 `json:"reservedUsd"`
	RemainingUSD float64 `json:"remainingUsd"`
	CallUSD      float64 `json:"callLimitUsd"`
	INR          float64 `json:"usdToInr"`
}

type Ledger struct {
	st   store.Store
	cfg  config.Config
	mu   sync.Mutex
	boot time.Time
}

func NewLedger(st store.Store, cfg config.Config) *Ledger {
	return &Ledger{st: st, cfg: cfg, boot: time.Now()}
}

func (l *Ledger) update(ctx context.Context, fn func(*state) error) (state, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for attempt := 0; attempt < 5; attempt++ {
		s := state{}
		b, gen, err := l.st.Get(ctx, object)
		switch {
		case errors.Is(err, store.ErrNotFound):
			gen = store.MustNotExist
		case err != nil:
			return s, fmt.Errorf("read spend: %w", err)
		default:
			if err := json.Unmarshal(b, &s); err != nil {
				return s, fmt.Errorf("spend record is unreadable: %w", err)
			}
		}
		if s.Reserved == nil {
			s.Reserved = map[string]reservation{}
		}
		// A reservation that outlived any possible call is charged in full.
		for id, r := range s.Reserved {
			if time.Since(r.At) > l.cfg.CallMax+2*time.Minute {
				s.SpentUSD += r.USD
				delete(s.Reserved, id)
			}
		}
		if fn == nil {
			return s, nil
		}
		if err := fn(&s); err != nil {
			return s, err
		}
		out, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return s, err
		}
		err = l.st.Put(ctx, object, "application/json", out, gen)
		if errors.Is(err, store.ErrPrecondition) {
			continue
		}
		if err != nil {
			return s, fmt.Errorf("save spend: %w", err)
		}
		return s, nil
	}
	return state{}, store.ErrPrecondition
}

func (l *Ledger) status(s state) Status {
	r := 0.0
	for _, v := range s.Reserved {
		r += v.USD
	}
	return Status{LimitUSD: l.cfg.AppBudgetUSD, SpentUSD: s.SpentUSD, ReservedUSD: r,
		RemainingUSD: max(0, l.cfg.AppBudgetUSD-s.SpentUSD-r), CallUSD: l.cfg.CallBudgetUSD, INR: l.cfg.USDToINR}
}

func (l *Ledger) Status(ctx context.Context) (Status, error) {
	s, err := l.update(ctx, nil)
	return l.status(s), err
}

// Reserve sets money aside before a call starts and returns the amount granted.
func (l *Ledger) Reserve(ctx context.Context, id string) (float64, error) {
	granted := 0.0
	_, err := l.update(ctx, func(s *state) error {
		granted = min(l.cfg.CallBudgetUSD, l.status(*s).RemainingUSD)
		if granted < min(0.10, l.cfg.CallBudgetUSD) {
			return ErrExhausted
		}
		s.Reserved[id] = reservation{USD: granted, At: time.Now()}
		return nil
	})
	return granted, err
}

// Settle replaces a reservation with the actual estimate.
func (l *Ledger) Settle(ctx context.Context, id string, usd float64) error {
	_, err := l.update(ctx, func(s *state) error {
		delete(s.Reserved, id)
		s.SpentUSD += usd
		return nil
	})
	return err
}

// Add records spend outside a reservation, such as the handoff checker.
func (l *Ledger) Add(ctx context.Context, usd float64) error {
	if usd <= 0 {
		return nil
	}
	_, err := l.update(ctx, func(s *state) error { s.SpentUSD += usd; return nil })
	return err
}

// Meter estimates the cost of one call. Reported token usage is used when it
// arrives; audio not yet covered by a report is priced from its duration.
type Meter struct {
	cfg                     config.Config
	mu                      sync.Mutex
	reported, inSec, outSec float64
	tokIn, tokOut           int64
}

func NewMeter(cfg config.Config) *Meter { return &Meter{cfg: cfg} }

const audioTokensPerSecond = 32 // deliberately on the high side

func (m *Meter) AudioIn(pcm16kBytes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inSec += float64(pcm16kBytes) / 32000
}

func (m *Meter) AudioOut(pcm24kBytes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.outSec += float64(pcm24kBytes) / 48000
}

func price(total int32, details []*genai.ModalityTokenCount, audio, text float64) float64 {
	var audioTok, textTok int32
	for _, d := range details {
		if d.Modality == genai.MediaModalityText {
			textTok += d.TokenCount
		} else {
			audioTok += d.TokenCount
		}
	}
	if rest := total - audioTok - textTok; rest > 0 { // unlabelled tokens are priced as audio
		audioTok += rest
	}
	return (float64(audioTok)*audio + float64(textTok)*text) / 1e6
}

func (m *Meter) Usage(u *genai.GenerateContentResponseUsageMetadata) {
	if u == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in := u.PromptTokenCount + u.ToolUsePromptTokenCount
	out := u.CandidatesTokenCount + u.ThoughtsTokenCount
	if in == 0 && out == 0 {
		return
	}
	m.reported += price(in, u.PromptTokensDetails, m.cfg.PriceAudioIn, m.cfg.PriceTextIn)
	m.reported += price(out, u.CandidatesTokensDetails, m.cfg.PriceAudioOut, m.cfg.PriceTextOut)
	m.tokIn += int64(in)
	m.tokOut += int64(out)
	m.inSec, m.outSec = 0, 0
}

func (m *Meter) Totals() (usd float64, tokensIn, tokensOut int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pending := audioTokensPerSecond * (m.inSec*m.cfg.PriceAudioIn + m.outSec*m.cfg.PriceAudioOut) / 1e6
	return m.reported + pending, m.tokIn, m.tokOut
}
