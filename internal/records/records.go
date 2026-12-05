// Package records keeps calls, transcripts, handoff drafts and approved requests.
// It assumes a single running instance, which holds the live view in memory and writes through.
package records

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"upbeat-report-assist/internal/evidence"
	"upbeat-report-assist/internal/store"
)

const (
	StatusHeld       = "held"       // call still in progress
	StatusPending    = "pending"    // waiting for a rep
	StatusSuperseded = "superseded" // invalidated by a correction
	StatusApproved   = "approved"
	StatusDismissed  = "dismissed"
)

type Review struct {
	RuleID   string   `json:"ruleId"`
	Rule     string   `json:"rule"`
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing"`
	Note     string   `json:"note,omitempty"`
	By       string   `json:"by"`
}

type Draft struct {
	ID         string          `json:"id"`
	CallID     string          `json:"callId"`
	RentalID   string          `json:"rentalId"`
	TemplateID string          `json:"templateId"`
	Version    int             `json:"version"`
	Status     string          `json:"status"`
	Urgent     bool            `json:"urgent"`
	RuleID     string          `json:"ruleId"`
	Reason     string          `json:"reason"`
	Questions  []string        `json:"questions"` // the patient's own words
	Entry      *evidence.Entry `json:"entry"`     // nil means evidence unresolved
	RepNote    string          `json:"repNote"`
	Review     *Review         `json:"review"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	RequestID  string          `json:"requestId,omitempty"`
	Unsaved    bool            `json:"unsaved,omitempty"` // last write to storage failed
}

type Request struct {
	RequestID  string    `json:"requestId"`
	Queue      string    `json:"queue"`
	ApprovedAt time.Time `json:"approvedAt"`
	Evidence   string    `json:"evidence"` // "linked" or "unresolved"
	StripLink  string    `json:"stripLink,omitempty"`
	ReportLink string    `json:"reportLink"`
	Draft      Draft     `json:"draft"`
}

type Line struct {
	Seq     int       `json:"seq"`
	At      time.Time `json:"at"`
	Speaker string    `json:"speaker"` // patient, assistant, tool, system
	Text    string    `json:"text"`
	Source  string    `json:"source,omitempty"` // speech-transcript, typed, approved-line
}

type Call struct {
	CallID      string    `json:"callId"`
	RentalID    string    `json:"rentalId"`
	TemplateID  string    `json:"templateId"`
	Mode        string    `json:"mode"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Languages   []string  `json:"languages"`
	Turns       int       `json:"patientTurns"`
	TokensIn    int64     `json:"tokensIn"`
	TokensOut   int64     `json:"tokensOut"`
	CostUSD     float64   `json:"estimatedCostUsd"`
	EndReason   string    `json:"endReason"`
	Escalation  string    `json:"escalation"`
	RequestIDs  []string  `json:"requestIds"`
	LatencyMS   []int64   `json:"responseLatencyMs"`
	ToolActions []string  `json:"toolActions"`
}

func (c Call) Dir() string { return "rent_" + c.RentalID + "/" + c.CallID }

func NewID(prefix string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + "-" + time.Now().In(evidence.IST).Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

var (
	ErrNotFound   = errors.New("not found")
	ErrStale      = errors.New("the draft changed; reload it before approving")
	ErrNotPending = errors.New("this draft cannot be approved")
	ErrUnresolved = errors.New("evidence is unresolved; confirm saving it as unresolved")
	ErrWrite      = errors.New("could not save; the draft is kept, please try again")
)

type Service struct {
	st     store.Store
	repo   *evidence.Repo
	mu     sync.Mutex
	drafts map[string]Draft
	reqs   map[string]Request // by draft id
	calls  map[string]Call
	csvMu  sync.Mutex
}

func Open(ctx context.Context, st store.Store, repo *evidence.Repo) (*Service, error) {
	s := &Service{st: st, repo: repo, drafts: map[string]Draft{}, reqs: map[string]Request{}, calls: map[string]Call{}}
	load := func(prefix, suffix string, fn func([]byte) error) error {
		names, err := st.List(ctx, prefix)
		if err != nil {
			return fmt.Errorf("list %s: %w", prefix, err)
		}
		for _, n := range names {
			if !strings.HasSuffix(n, suffix) {
				continue
			}
			b, _, err := st.Get(ctx, n)
			if err != nil {
				return fmt.Errorf("read %s: %w", n, err)
			}
			if err := fn(b); err != nil {
				return fmt.Errorf("parse %s: %w", n, err)
			}
		}
		return nil
	}
	if err := load("drafts/", ".json", func(b []byte) error {
		var d Draft
		err := json.Unmarshal(b, &d)
		if d.Status == StatusHeld { // the instance stopped mid-call; keep the draft for the rep
			d.Status = StatusPending
		}
		s.drafts[d.ID] = d
		return err
	}); err != nil {
		return nil, err
	}
	if err := load("requests/", ".json", func(b []byte) error {
		var r Request
		err := json.Unmarshal(b, &r)
		s.reqs[r.Draft.ID] = r
		if d, ok := s.drafts[r.Draft.ID]; ok {
			d.Status, d.RequestID = StatusApproved, r.RequestID
			s.drafts[d.ID] = d
		}
		return err
	}); err != nil {
		return nil, err
	}
	err := load("rent_", "/call.json", func(b []byte) error {
		var c Call
		err := json.Unmarshal(b, &c)
		s.calls[c.CallID] = c
		return err
	})
	return s, err
}

func (s *Service) putJSON(ctx context.Context, name string, v any, ifGen int64) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.st.Put(ctx, name, "application/json", b, ifGen)
}

// SaveDraft keeps the draft in memory even if the write fails, and reports the failure.
func (s *Service) SaveDraft(ctx context.Context, d Draft) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveDraftLocked(ctx, d)
}

func (s *Service) saveDraftLocked(ctx context.Context, d Draft) error {
	// A decision already taken by a rep is never overwritten by the call that produced the draft.
	if old, ok := s.drafts[d.ID]; ok && (old.Status == StatusApproved && d.RequestID != old.RequestID || old.Status == StatusDismissed && d.Status != StatusDismissed) {
		return nil
	}
	d.Questions = slices.Clone(d.Questions)
	if d.Entry != nil {
		e := *d.Entry
		d.Entry = &e
	}
	d.UpdatedAt = time.Now().In(evidence.IST)
	d.Unsaved = false
	err := s.putJSON(ctx, "drafts/"+d.ID+".json", d, store.Any)
	d.Unsaved = err != nil
	s.drafts[d.ID] = d
	return err
}

func (s *Service) Draft(id string) (Draft, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[id]
	if !ok {
		return Draft{}, ErrNotFound
	}
	return d, nil
}

func (s *Service) Drafts() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Draft{}
	for _, d := range s.drafts {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Urgent != out[j].Urgent {
			return out[i].Urgent
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (s *Service) Queue() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Request{}
	for _, r := range s.reqs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ApprovedAt.After(out[j].ApprovedAt) })
	return out
}

// SetReview attaches the checker result without changing what the rep is approving.
func (s *Service) SetReview(ctx context.Context, id string, version int, r Review) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[id]
	if !ok || d.Version != version || d.Status == StatusApproved {
		return nil
	}
	d.Review = &r
	return s.saveDraftLocked(ctx, d)
}

type Approval struct {
	Version        int    `json:"version"`
	RepNote        string `json:"repNote"`
	SaveUnresolved bool   `json:"saveUnresolved"`
}

// Approve is the only way a request is created. It is validated here and is idempotent:
// the request object is keyed by draft and written with a create-only precondition.
func (s *Service) Approve(ctx context.Context, id string, a Approval) (Request, error) {
	r, created, err := s.approve(ctx, id, a)
	if err == nil && created {
		// The request is already saved; a failed index update is repaired by the next write.
		if cerr := s.writeCSV(ctx); cerr != nil {
			log.Printf("calls.csv update failed: %v", cerr)
		}
	}
	return r, err
}

func (s *Service) approve(ctx context.Context, id string, a Approval) (Request, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.reqs[id]; ok {
		return r, false, nil
	}
	d, ok := s.drafts[id]
	if !ok {
		return Request{}, false, ErrNotFound
	}
	if d.Status != StatusPending {
		return Request{}, false, ErrNotPending
	}
	if d.Version != a.Version {
		return Request{}, false, ErrStale
	}
	if len(a.RepNote) > 2000 {
		return Request{}, false, errors.New("note is too long")
	}
	r := Request{RequestID: NewID("CR"), Queue: "CX team", ApprovedAt: time.Now().In(evidence.IST), Evidence: "unresolved",
		ReportLink: "/api/staff/report/" + d.RentalID + "/" + d.TemplateID}
	if d.RuleID == "CX-ROUTE-02" || d.RuleID == "CX-ROUTE-03" || d.RuleID == "CX-ROUTE-04" {
		r.Queue = "Clinical review"
	}
	if d.Entry == nil {
		if !a.SaveUnresolved {
			return Request{}, false, ErrUnresolved
		}
	} else {
		e, err := s.repo.Entry(ctx, d.RentalID, d.TemplateID, d.Entry.EpisodeID)
		if err != nil {
			return Request{}, false, fmt.Errorf("evidence does not belong to this session: %w", err)
		}
		d.Entry, r.Evidence = &e, "linked"
		if e.HasStrip {
			r.StripLink = "/api/staff/strip/" + d.RentalID + "/" + d.TemplateID + "/" + e.EpisodeID
		}
	}
	d.RepNote, d.Status, d.RequestID, d.Unsaved = a.RepNote, StatusApproved, r.RequestID, false
	r.Draft = d
	err := s.putJSON(ctx, "requests/"+d.ID+".json", r, store.MustNotExist)
	if errors.Is(err, store.ErrPrecondition) { // an earlier attempt succeeded
		b, _, gerr := s.st.Get(ctx, "requests/"+d.ID+".json")
		if gerr != nil || json.Unmarshal(b, &r) != nil {
			return Request{}, false, ErrWrite
		}
		d, err = r.Draft, nil
	}
	if err != nil {
		return Request{}, false, fmt.Errorf("%w (%v)", ErrWrite, err)
	}
	s.reqs[d.ID] = r
	// The request is the record of truth. The copies below are conveniences.
	_ = s.saveDraftLocked(ctx, d)
	if c, ok := s.calls[d.CallID]; ok {
		c.RequestIDs = append(c.RequestIDs, r.RequestID)
		s.calls[c.CallID] = c
		_ = s.putJSON(ctx, c.Dir()+"/handoff.json", r, store.Any)
		_ = s.putJSON(ctx, c.Dir()+"/call.json", c, store.Any)
	}
	return r, true, nil
}

func (s *Service) Dismiss(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[id]
	if !ok {
		return ErrNotFound
	}
	if d.Status != StatusPending {
		return ErrNotPending
	}
	d.Status = StatusDismissed
	if err := s.saveDraftLocked(ctx, d); err != nil {
		return ErrWrite
	}
	return nil
}

// SaveCall writes the transcript, the call record and the CSV index.
func (s *Service) SaveCall(ctx context.Context, c Call, lines []Line) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, l := range lines {
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	err1 := s.st.Put(ctx, c.Dir()+"/transcript.jsonl", "application/x-ndjson", b.Bytes(), store.Any)
	s.mu.Lock()
	if old, ok := s.calls[c.CallID]; ok && len(old.RequestIDs) > len(c.RequestIDs) {
		c.RequestIDs = old.RequestIDs
	}
	s.calls[c.CallID] = c
	err2 := s.putJSON(ctx, c.Dir()+"/call.json", c, store.Any)
	s.mu.Unlock()
	return errors.Join(err1, err2, s.writeCSV(ctx))
}

func (s *Service) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Call{}
	for _, c := range s.calls {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	return out
}

var header = []string{"call_id", "rental_id", "template_id", "mode", "start_ist", "end_ist", "duration_seconds", "languages",
	"patient_turns", "tokens_in", "tokens_out", "estimated_cost_usd", "end_reason", "escalation", "request_ids", "transcript_path"}

// cell stops spreadsheet programs treating stored text as a formula.
func cell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func row(c Call) []string {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(evidence.IST).Format("2006-01-02 15:04:05")
	}
	dur := ""
	if !c.End.IsZero() {
		dur = strconv.Itoa(int(c.End.Sub(c.Start).Seconds()))
	}
	r := []string{c.CallID, c.RentalID, c.TemplateID, c.Mode, stamp(c.Start), stamp(c.End), dur, strings.Join(c.Languages, " "),
		strconv.Itoa(c.Turns), strconv.FormatInt(c.TokensIn, 10), strconv.FormatInt(c.TokensOut, 10), strconv.FormatFloat(c.CostUSD, 'f', 4, 64),
		c.EndReason, c.Escalation, strings.Join(c.RequestIDs, " "), c.Dir() + "/transcript.jsonl"}
	for i := range r {
		r[i] = cell(r[i])
	}
	return r
}

// writeCSV merges existing rows with current calls so that no row is ever dropped.
func (s *Service) writeCSV(ctx context.Context) error {
	s.csvMu.Lock()
	defer s.csvMu.Unlock()
	for attempt := 0; attempt < 5; attempt++ {
		old, gen, err := s.st.Get(ctx, "calls.csv")
		if errors.Is(err, store.ErrNotFound) {
			gen, err = store.MustNotExist, nil
		}
		if err != nil {
			return err
		}
		rows := map[string][]string{}
		if len(old) > 0 {
			all, err := csv.NewReader(bytes.NewReader(old)).ReadAll()
			if err != nil {
				return fmt.Errorf("existing calls.csv is unreadable, leaving it untouched: %w", err)
			}
			for _, r := range all[1:] {
				rows[r[0]] = r
			}
		}
		for _, c := range s.Calls() {
			rows[c.CallID] = row(c)
		}
		ids := make([]string, 0, len(rows))
		for id := range rows {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var b bytes.Buffer
		w := csv.NewWriter(&b)
		_ = w.Write(header)
		for _, id := range ids {
			_ = w.Write(rows[id])
		}
		w.Flush()
		err = s.st.Put(ctx, "calls.csv", "text/csv; charset=utf-8", b.Bytes(), gen)
		if !errors.Is(err, store.ErrPrecondition) {
			return err
		}
	}
	return store.ErrPrecondition
}

// Transcript returns the stored transcript of a call.
func (s *Service) Transcript(ctx context.Context, c Call) ([]byte, error) {
	b, _, err := s.st.Get(ctx, c.Dir()+"/transcript.jsonl")
	return b, err
}
