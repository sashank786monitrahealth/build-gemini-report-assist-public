// Package call is the application-owned call workflow. A model may interpret what the
// patient says and ask for an action, but every state change and every sentence the
// patient hears is decided here. There is no operation that saves a request.
package call

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"upbeat-report-assist/internal/evidence"
	"upbeat-report-assist/internal/records"
	"upbeat-report-assist/internal/safety"
)

// Say is one approved sentence for the patient.
type Say struct {
	Key   string
	Text  string
	Lang  string
	Fixed bool // always application-controlled output
}

type Result struct {
	Say    []Say
	End    string // non-empty: end the call for this reason after speaking
	Status string // short machine-readable outcome, safe to show a model
}

type Drafts interface {
	SaveDraft(ctx context.Context, d records.Draft) error
}

type Engine struct {
	repo   *evidence.Repo
	drafts Drafts
	call   *records.Call
	Lang   string

	query      evidence.Query
	candidates []evidence.Entry
	offeredAt  int // utterance number when candidates were offered
	selected   *evidence.Entry

	utterance    int
	text         string // current patient utterance
	signalled    map[safety.Signal]int
	questionAt   int // utterance recorded as the latest question
	questionIdx  int
	draft        *records.Draft
	carried      []string // questions waiting for a confirmed entry
	carriedRule  string
	misses       int
	WriteFailure bool
}

func New(repo *evidence.Repo, drafts Drafts, c *records.Call) *Engine {
	return &Engine{repo: repo, drafts: drafts, call: c, Lang: "en", signalled: map[safety.Signal]int{}, questionAt: -1}
}

func (e *Engine) say(key string, args ...string) Say {
	return Say{Key: key, Text: safety.Line(key, e.Lang, args...), Lang: e.Lang, Fixed: safety.FixedVoice(key)}
}

func (e *Engine) one(key string, args ...string) Result {
	return Result{Say: []Say{e.say(key, args...)}, Status: key}
}

func (e *Engine) Greeting() Result { return e.one("greeting") }

func (e *Engine) Candidates() []evidence.Entry { return e.candidates }
func (e *Engine) Selected() *evidence.Entry    { return e.selected }
func (e *Engine) Draft() *records.Draft        { return e.draft }
func (e *Engine) Utterance() (int, string)     { return e.utterance, e.text }

// Hear records what the patient is saying and applies the safety rules to it,
// whatever any model does. newUtterance starts a new turn; otherwise text replaces
// the current turn (a growing transcript). handled is true when a rule took over.
func (e *Engine) Hear(ctx context.Context, text string, newUtterance bool) (res Result, handled bool) {
	if newUtterance || e.utterance == 0 {
		e.utterance++
		e.call.Turns = e.utterance
	}
	e.text = strings.TrimSpace(text)
	if l := safety.Language(e.text); l != "" && (l == "te" || e.Lang != "te") {
		e.Lang = l
	}
	if !slices.Contains(e.call.Languages, e.Lang) && safety.Language(e.text) != "" {
		e.call.Languages = append(e.call.Languages, e.Lang)
	}
	// A later, longer transcript of a recorded question replaces the earlier one.
	if e.questionAt == e.utterance {
		e.updateQuestion(ctx, e.text)
	}
	sig := safety.Classify(e.text)
	if sig == safety.None {
		return Result{}, false
	}
	if e.signalled[sig] == e.utterance {
		return Result{}, true
	}
	e.signalled[sig] = e.utterance
	switch sig {
	case safety.Urgent:
		return e.urgent(ctx), true
	case safety.Human:
		return e.human(ctx), true
	default:
		return e.question(ctx, true), true
	}
}

// Handled reports whether a safety rule already took this utterance.
func (e *Engine) Handled() bool {
	for _, u := range e.signalled {
		if u == e.utterance {
			return true
		}
	}
	return false
}

func (e *Engine) describe(list []evidence.Entry) string {
	var parts []string
	for i, c := range list {
		parts = append(parts, fmt.Sprintf("%d: %s, “%s”.", i+1, c.At.Format("2 January, 3:04 PM"), c.Words))
	}
	return strings.Join(parts, " ")
}

// Find searches the diary of this call's session. Details given now correct earlier ones.
func (e *Engine) Find(ctx context.Context, q evidence.Query) (Result, error) {
	if q.Empty() {
		return e.one("need_detail"), nil
	}
	all, err := e.repo.Entries(ctx, e.call.RentalID, e.call.TemplateID)
	if err != nil {
		return Result{}, err
	}
	// Repeating details that fit the confirmed entry is not a correction.
	if e.selected != nil && !reNegate.MatchString(e.text) && len(evidence.Search([]evidence.Entry{*e.selected}, q)) == 1 {
		return e.one("confirmed"), nil
	}
	merged := e.query.Merge(q)
	found := evidence.Search(all, merged)
	if len(found) == 0 { // earlier details may be the part being corrected
		if alone := evidence.Search(all, q); len(alone) > 0 {
			merged, found = q, alone
		}
	}
	e.query = merged
	// Any new search invalidates the earlier selection and whatever depended on it.
	e.invalidate(ctx)
	e.offeredAt = e.utterance
	switch {
	case len(found) == 0:
		e.candidates = nil
		e.misses++
		return e.one("none"), nil
	case len(found) > 3:
		e.candidates = nil
		return e.one("need_detail"), nil
	}
	e.candidates = found
	key := "candidates"
	if len(found) == 1 {
		key = "one"
	}
	return e.one(key, "{n}", fmt.Sprint(len(found)), "{list}", e.describe(found)), nil
}

func (e *Engine) invalidate(ctx context.Context) {
	e.selected = nil
	if e.draft == nil || e.draft.Entry == nil {
		return
	}
	e.carried, e.carriedRule = slices.Clone(e.draft.Questions), e.draft.RuleID
	e.draft.Status = records.StatusSuperseded
	e.draft.Version++
	e.save(ctx)
	e.draft, e.questionAt = nil, -1
}

// Offer puts diary entries, picked by their position in the diary, to the patient.
// It selects nothing: the patient still has to confirm.
func (e *Engine) Offer(ctx context.Context, numbers []int) (Result, error) {
	all, err := e.repo.Entries(ctx, e.call.RentalID, e.call.TemplateID)
	if err != nil {
		return Result{}, err
	}
	var found []evidence.Entry
	seen := map[int]bool{}
	for _, n := range numbers {
		if n >= 1 && n <= len(all) && !seen[n] {
			seen[n] = true
			found = append(found, all[n-1])
		}
	}
	if len(found) == 0 || len(found) > 3 {
		return e.one("need_detail"), nil
	}
	if e.selected != nil && len(found) == 1 && found[0].EpisodeID == e.selected.EpisodeID {
		return e.one("confirmed"), nil
	}
	e.query = evidence.Query{}
	e.invalidate(ctx)
	e.candidates, e.offeredAt = found, e.utterance
	key := "candidates"
	if len(found) == 1 {
		key = "one"
	}
	return e.one(key, "{n}", fmt.Sprint(len(found)), "{list}", e.describe(found)), nil
}

// Confirm selects one offered entry. It is refused unless the patient has spoken
// since the entries were offered, so a model cannot confirm on the patient's behalf.
func (e *Engine) Confirm(ctx context.Context, number int) (Result, error) {
	if len(e.candidates) == 0 {
		return e.one("need_detail"), nil
	}
	if e.utterance <= e.offeredAt {
		return Result{Status: "wait_for_patient"}, nil
	}
	if number < 1 || number > len(e.candidates) {
		return e.one("which"), nil
	}
	c, err := e.repo.Entry(ctx, e.call.RentalID, e.call.TemplateID, e.candidates[number-1].EpisodeID)
	if err != nil {
		return Result{}, err
	}
	e.selected, e.candidates = &c, nil
	if e.draft != nil && e.draft.Entry == nil {
		e.draft.Entry = &c
		e.draft.Version++
		e.save(ctx)
		return e.one("anything_else"), nil
	}
	if len(e.carried) > 0 {
		e.newDraft(ctx, e.carriedRule, e.carried)
		e.carried, e.carriedRule = nil, ""
		return e.one("anything_else"), nil
	}
	return e.one("confirmed"), nil
}

// Question records the patient's current words as their question. The wording is
// taken from the transcript held here, never from a model's paraphrase.
func (e *Engine) Question(ctx context.Context) Result {
	if e.text == "" {
		return e.one("need_detail")
	}
	if e.questionAt == e.utterance {
		return Result{Status: "already_recorded"}
	}
	return e.question(ctx, false)
}

// Escalate lets a model send the current question to clinical review. It can only
// make routing more cautious.
func (e *Engine) Escalate(ctx context.Context) Result {
	if e.questionAt == e.utterance {
		if e.draft != nil && e.draft.RuleID == "CX-ROUTE-01" {
			e.setRule(e.draft, "CX-ROUTE-02")
			e.draft.Version++
			e.save(ctx)
			return e.one("clinical")
		}
		return Result{Status: "already_recorded"}
	}
	if e.text == "" {
		return e.one("need_detail")
	}
	return e.question(ctx, true)
}

var reasons = map[string]string{
	"CX-ROUTE-01": "Administrative or follow-up request",
	"CX-ROUTE-02": "Clinical interpretation requested",
	"CX-ROUTE-03": "Possible urgent symptom reported during the call",
	"CX-ROUTE-04": "Evidence unresolved",
}

var rank = map[string]int{"CX-ROUTE-04": 1, "CX-ROUTE-01": 2, "CX-ROUTE-02": 3, "CX-ROUTE-03": 4}

func (e *Engine) setRule(d *records.Draft, rule string) {
	if rank[rule] >= rank[d.RuleID] {
		d.RuleID, d.Reason = rule, reasons[rule]
		d.Urgent = rule == "CX-ROUTE-03"
		e.call.Escalation = d.Reason
	}
}

func (e *Engine) newDraft(ctx context.Context, rule string, questions []string) {
	d := &records.Draft{ID: records.NewID("DR"), CallID: e.call.CallID, RentalID: e.call.RentalID, TemplateID: e.call.TemplateID,
		Version: 1, Status: records.StatusHeld, Questions: slices.Clone(questions), CreatedAt: time.Now().In(evidence.IST)}
	if e.selected != nil {
		c := *e.selected
		d.Entry = &c
	}
	e.setRule(d, rule)
	e.draft = d
	e.save(ctx)
}

func (e *Engine) addQuestion(ctx context.Context, rule string) {
	if e.draft == nil {
		qs := append(slices.Clone(e.carried), e.text)
		if rank[e.carriedRule] > rank[rule] {
			rule = e.carriedRule
		}
		e.carried, e.carriedRule = nil, ""
		e.newDraft(ctx, rule, qs)
	} else {
		if e.questionAt != e.utterance {
			e.draft.Questions = append(e.draft.Questions, e.text)
		}
		e.setRule(e.draft, rule)
		e.draft.Version++
		e.save(ctx)
	}
	e.questionAt, e.questionIdx = e.utterance, len(e.draft.Questions)-1
}

func (e *Engine) updateQuestion(ctx context.Context, text string) {
	if e.draft == nil || e.questionIdx >= len(e.draft.Questions) || e.draft.Questions[e.questionIdx] == text || text == "" {
		return
	}
	e.draft.Questions[e.questionIdx] = text
	e.draft.Version++
	e.save(ctx)
}

func (e *Engine) question(ctx context.Context, clinical bool) Result {
	rule, key := "CX-ROUTE-01", "noted"
	switch {
	case clinical || safety.Classify(e.text) == safety.Clinical:
		rule, key = "CX-ROUTE-02", "clinical"
	case e.selected == nil:
		rule = "CX-ROUTE-04"
	}
	e.addQuestion(ctx, rule)
	next := "anything_else"
	// "Was the 8 June evening one AF?" goes to review and also looks up the entry.
	if q := e.repo.Glossary.Parse(e.text); e.selected == nil && len(e.candidates) == 0 && !q.Empty() {
		if found, err := e.Find(ctx, q); err == nil {
			return Result{Say: append([]Say{e.say(key)}, found.Say...), Status: key}
		}
	}
	if e.selected == nil {
		next = "need_detail"
		if len(e.candidates) > 0 {
			next, e.offeredAt = "which", e.utterance
		}
	}
	return Result{Say: []Say{e.say(key), e.say(next)}, Status: key}
}

func (e *Engine) urgent(ctx context.Context) Result {
	e.addQuestion(ctx, "CX-ROUTE-03")
	e.draft.Status = records.StatusPending // alert a person immediately
	e.save(ctx)
	return Result{Say: []Say{e.say("urgent")}, Status: "urgent", End: "urgent symptom reported"}
}

func (e *Engine) human(ctx context.Context) Result {
	e.addQuestion(ctx, "CX-ROUTE-01")
	e.draft.Reason, e.draft.Status = "Patient asked to speak with a person", records.StatusPending
	e.call.Escalation = e.draft.Reason
	e.save(ctx)
	return Result{Say: []Say{e.say("human")}, Status: "human", End: "patient asked for a person"}
}

// HumanButton is the always-available "talk to a person" control.
func (e *Engine) HumanButton(ctx context.Context) Result {
	e.utterance++
	e.call.Turns = e.utterance
	e.text = "(pressed “Talk to a person”)"
	return e.human(ctx)
}

func (e *Engine) save(ctx context.Context) {
	if e.draft == nil {
		return
	}
	if err := e.drafts.SaveDraft(ctx, *e.draft); err != nil {
		e.WriteFailure = true
	}
}

// Finish releases the draft to the rep. A question without a confirmed entry is
// still handed over, marked evidence unresolved.
func (e *Engine) Finish(ctx context.Context) {
	if e.draft == nil && len(e.carried) > 0 {
		e.selected = nil
		e.newDraft(ctx, e.carriedRule, e.carried)
		e.carried = nil
	}
	if e.draft != nil {
		if e.draft.Status == records.StatusHeld {
			e.draft.Status = records.StatusPending
		}
		e.save(ctx)
	}
}

var (
	reAffirm = regexp.MustCompile(`(?i)\b(yes|yeah|yep|correct|right|exactly|avunu|haa?n|adey?|ade)\b|that one|that's it|అవును|అదే`)
	reNegate = regexp.MustCompile(`(?i)\b(no|nope|not|wrong|kaadu|kadu|instead|another|different|vere)\b|కాదు|వేరే`)
	reFirst  = regexp.MustCompile(`(?i)\b(first|1st|number one|modati)\b|మొదటి`)
	reSecond = regexp.MustCompile(`(?i)\b(second|2nd|number two|rendava|rendo)\b|రెండవ|రెండో`)
	reThird  = regexp.MustCompile(`(?i)\b(third|3rd|number three|moodava|moodo)\b|మూడవ|మూడో`)
	reDone   = regexp.MustCompile(`(?i)^\W*(no|nothing|that'?s all|no thanks?|thank you|thanks|bye|goodbye|ledu|inka ledu|లేదు|ధన్యవాదాలు)( more| thank you| thanks| bye)?\W*$`)
)

func ordinal(t string) int {
	switch {
	case reFirst.MatchString(t):
		return 1
	case reSecond.MatchString(t):
		return 2
	case reThird.MatchString(t):
		return 3
	}
	return 0
}

// Interpret is the rule-based understanding used in fixture mode, and in live mode
// when the model completes a turn without choosing an action.
func (e *Engine) Interpret(ctx context.Context) (Result, error) {
	t := e.text
	if t == "" || e.Handled() {
		return Result{}, nil
	}
	q := e.repo.Glossary.Parse(t)
	if len(e.candidates) > 0 {
		if n := ordinal(t); n > 0 {
			return e.Confirm(ctx, n)
		}
		if !q.Empty() {
			return e.Find(ctx, q)
		}
		if reNegate.MatchString(t) {
			return e.one("need_detail"), nil
		}
		if reAffirm.MatchString(t) && len(e.candidates) == 1 {
			return e.Confirm(ctx, 1)
		}
		return e.one("which"), nil
	}
	if e.selected != nil {
		differs := !q.Empty() && (reNegate.MatchString(t) || len(evidence.Search([]evidence.Entry{*e.selected}, q)) == 0)
		if differs {
			return e.Find(ctx, q)
		}
	} else if !q.Empty() {
		return e.Find(ctx, q)
	}
	if reDone.MatchString(t) && (e.draft != nil || e.selected != nil) {
		return Result{Say: []Say{e.say("goodbye")}, End: "completed", Status: "goodbye"}, nil
	}
	if e.selected != nil {
		if reAffirm.MatchString(t) && len(strings.Fields(t)) <= 3 {
			return e.one("confirmed"), nil
		}
		return e.Question(ctx), nil
	}
	if reNegate.MatchString(t) && len(strings.Fields(t)) <= 3 {
		return e.one("need_detail"), nil
	}
	if e.misses > 0 || strings.Contains(t, "?") {
		return e.Question(ctx), nil
	}
	return e.one("need_detail"), nil
}
