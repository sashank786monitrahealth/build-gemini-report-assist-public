package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/evidence"
	"upbeat-report-assist/internal/records"
	"upbeat-report-assist/internal/safety"
	"upbeat-report-assist/internal/store"
	"upbeat-report-assist/internal/voice"
)

type app struct {
	t     *testing.T
	s     *Server
	web   *httptest.Server
	staff *http.Client
}

func newApp(t *testing.T, change func(*config.Config)) *app {
	cfg, err := config.Parse(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&cfg)
	}
	repo, _ := evidence.NewFixtures()
	s, err := New(context.Background(), cfg, repo, store.NewLocal(t.TempDir()), fstest.MapFS{"index.html": {Data: []byte("<title>app</title>")}})
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, s: s, web: httptest.NewServer(s.Handler())}
	t.Cleanup(s.Shutdown) // wait for call records to be written before the temp folder is removed
	t.Cleanup(a.web.Close)
	a.staff = a.login("staff")
	return a
}

func (a *app) login(code string) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	r, err := c.Post(a.web.URL+"/api/login", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil || r.StatusCode != 200 {
		a.t.Fatal("login", err)
	}
	return c
}

func (a *app) get(c *http.Client, path string) (int, []byte) {
	r, err := c.Get(a.web.URL + path)
	if err != nil {
		a.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, b
}

type phone struct {
	t  *testing.T
	ws *websocket.Conn
}

func (a *app) dial(c *http.Client) *phone {
	d := websocket.Dialer{Jar: c.Jar}
	ws, _, err := d.Dial("ws"+strings.TrimPrefix(a.web.URL, "http")+"/ws/call", nil)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { ws.Close() })
	p := &phone{a.t, ws}
	p.send(msg{"type": "start", "rentalId": "DEMO-100245", "templateId": "9000000000000001"})
	return p
}

func (p *phone) send(m msg) {
	if err := p.ws.WriteJSON(m); err != nil {
		p.t.Fatal(err)
	}
}

// until reads messages, acknowledging playback, until one matches.
func (p *phone) until(match func(msg) bool) msg {
	_ = p.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m msg
		if err := p.ws.ReadJSON(&m); err != nil {
			p.t.Fatal(err)
		}
		if m["type"] == "line" && m["id"] != "prompt" {
			p.send(msg{"type": "playback_done", "id": m["id"]})
		}
		if match(m) {
			return m
		}
	}
}

func key(k string) func(msg) bool {
	return func(m msg) bool { return m["type"] == "line" && m["key"] == k }
}
func kind(k string) func(msg) bool { return func(m msg) bool { return m["type"] == k } }

func (p *phone) say(text, expect string) {
	p.send(msg{"type": "text", "text": text})
	p.until(key(expect))
}

type state struct {
	Active []records.Call    `json:"active"`
	Drafts []records.Draft   `json:"drafts"`
	Queue  []records.Request `json:"queue"`
	Calls  []records.Call    `json:"calls"`
}

func (a *app) state() state {
	code, b := a.get(a.staff, "/api/staff/state")
	var s state
	if code != 200 || json.Unmarshal(b, &s) != nil {
		a.t.Fatal(code, string(b))
	}
	return s
}

func (a *app) wait(ok func(state) bool) state {
	for range 100 {
		if s := a.state(); ok(s) {
			return s
		}
		time.Sleep(30 * time.Millisecond)
	}
	a.t.Fatal("condition not reached")
	return state{}
}

func TestFullCallToReviewerQueue(t *testing.T) {
	a := newApp(t, nil)
	caller := a.login("demo")
	if code, _ := a.get(caller, "/api/staff/state"); code != 401 {
		t.Fatal("caller must not see the rep view", code)
	}
	if code, _ := a.get(caller, "/api/staff/strip/DEMO-100245/9000000000000001/1780931052000000"); code != 401 {
		t.Fatal("strips are staff only", code)
	}
	p := a.dial(caller)
	p.until(key("greeting"))
	p.say("June 8 na naaku gunde fast ga kottukundi", "candidates")
	p.say("sayantram adi", "one")
	p.say("avunu", "confirmed")
	p.say("Was this AF?", "clinical")
	if s := a.state(); len(s.Drafts) != 0 || len(s.Active) != 1 || len(s.Queue) != 0 {
		t.Fatalf("rep inbox stays quiet during the call: %+v", s)
	}
	p.send(msg{"type": "hangup"})
	p.until(kind("ended"))
	s := a.wait(func(s state) bool { return len(s.Drafts) == 1 && s.Drafts[0].Review != nil && len(s.Active) == 0 })
	d := s.Drafts[0]
	body, _ := json.Marshal(records.Approval{Version: d.Version, RepNote: "Please review"})
	var ids []string
	for range 2 {
		r, err := a.staff.Post(a.web.URL+"/api/staff/drafts/"+d.ID+"/approve", "application/json", strings.NewReader(string(body)))
		if err != nil || r.StatusCode != 200 {
			t.Fatal(err, r.StatusCode)
		}
		var q records.Request
		_ = json.NewDecoder(r.Body).Decode(&q)
		ids = append(ids, q.RequestID)
	}
	if s := a.state(); ids[0] != ids[1] || len(s.Queue) != 1 {
		t.Fatal("approval must be idempotent", ids)
	}
	if code, _ := a.get(a.staff, "/api/staff/strip/DEMO-100245/9000000000000001/1780931052000000"); code != 200 {
		t.Fatal(code)
	}
	if code, _ := a.get(a.staff, "/api/staff/strip/DEMO-100251/9000000000000002/1780931052000000"); code != 404 {
		t.Fatal("cross-session evidence must be rejected", code)
	}
	code, b := a.get(a.staff, "/api/staff/transcript/"+d.CallID)
	if code != 200 || !strings.Contains(string(b), "Was this AF?") {
		t.Fatal(code, string(b))
	}
	if code, b := a.get(a.staff, "/inbox"); code != 200 || !strings.Contains(string(b), "app") {
		t.Fatal("page refresh must work", code)
	}
}

func TestSilenceEndsCall(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.SilencePrompt, c.SilenceEnd = 300*time.Millisecond, 700*time.Millisecond })
	p := a.dial(a.login("demo"))
	p.until(key("greeting"))
	p.until(key("still_there"))
	p.until(key("silence_end"))
	if m := p.until(kind("ended")); m["reason"] != "no response" {
		t.Fatal(m)
	}
}

func TestTimeLimitAndConcurrency(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.CallMax = 1200 * time.Millisecond })
	caller := a.login("demo")
	p := a.dial(caller)
	p.until(key("greeting"))
	a.dial(caller).until(kind("refused"))
	if m := p.until(kind("ended")); m["reason"] != "time limit reached" {
		t.Fatal(m)
	}
}

func TestCostLimitCutsCallAndAppLimitRefuses(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.AppBudgetUSD = 1 })
	caller := a.login("demo")
	p := a.dial(caller)
	p.until(key("greeting"))
	a.s.calls()[0].Usage(&genai.GenerateContentResponseUsageMetadata{CandidatesTokenCount: 80_000,
		CandidatesTokensDetails: []*genai.ModalityTokenCount{{Modality: genai.MediaModalityAudio, TokenCount: 80_000}}})
	if m := p.until(kind("ended")); m["reason"] != "cost limit reached" {
		t.Fatal(m)
	}
	s := a.wait(func(s state) bool { return len(s.Active) == 0 && len(s.Calls) == 1 && s.Calls[0].EndReason != "" })
	if s.Calls[0].CostUSD < 0.95 || s.Calls[0].CostUSD > 1 {
		t.Fatal(s.Calls[0].CostUSD)
	}
	if m := a.dial(caller).until(kind("refused")); !strings.Contains(m["message"].(string), "limit") {
		t.Fatal(m)
	}
}

type fakeLive struct{ texts []string }

func (f *fakeLive) Audio([]byte)  {}
func (f *fakeLive) Text(s string) { f.texts = append(f.texts, s) }
func (f *fakeLive) Close()        {}

// The model path, with the model replaced by scripted events.
func TestModelSpeechIsPlayedOnlyWhenItMatches(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.VoiceMode = "verified" })
	var got []msg
	c, err := a.s.startCall(context.Background(), "DEMO-100245", "9000000000000001", "en", func(m msg) { got = append(got, m) })
	if err != nil {
		t.Fatal(err)
	}
	defer c.end("test", "")
	c.live = &fakeLive{}
	last := func(kind string) msg {
		for i := len(got) - 1; i >= 0; i-- {
			if got[i]["type"] == kind {
				return got[i]
			}
		}
		return nil
	}
	turn := func(heard string) voice.Reply {
		c.PatientTranscript(heard, false)
		return c.FindEntries(voice.FindArgs{})
	}
	r := turn("8 June evening")
	if r.Say == "" {
		t.Fatal(r)
	}
	c.ModelAudio(make([]byte, 4800))
	c.ModelTranscript(r.Say, true)
	c.TurnComplete()
	if v := last("voice"); v["voice"] != "gemini" {
		t.Fatal(v)
	}
	c.PatientTranscript("8 June evening", true)

	c.PatientTranscript("yes", false)
	r = c.ChooseEntry(voice.ChooseArgs{Number: 1})
	c.ModelAudio(make([]byte, 4800))
	c.ModelTranscript(r.Say+" Your heart rhythm looks normal.", true)
	c.TurnComplete()
	if v := last("voice"); v["voice"] != "device" || v["audio"] != nil {
		t.Fatal("unapproved speech must be discarded", v)
	}
	c.PatientTranscript("yes", true)

	// A clinical question: the fixed line goes out on the device voice and the model is told to stay silent.
	c.PatientTranscript("Was this AF?", true)
	if l := last("line"); l["voice"] == "gemini" {
		t.Fatal(l)
	}
	found := false
	for _, m := range got {
		if m["key"] == "clinical" && m["voice"] == "device" && m["text"] == safety.Line("clinical", "en") {
			found = true
		}
	}
	if !found {
		t.Fatal("fixed clinical line missing")
	}
	id := c.engine.Draft().ID
	if r := c.FindEntries(voice.FindArgs{Day: 9}); r.Say != "" || c.engine.Draft() == nil || c.engine.Draft().ID != id {
		t.Fatal("model cannot move a clinical question elsewhere", r)
	}
	before := len(got)
	c.ModelAudio(make([]byte, 4800))
	c.ModelTranscript("That is not AF, do not worry.", true)
	c.TurnComplete()
	for _, m := range got[before:] {
		if m["audio"] != nil {
			t.Fatal("free model speech reached the patient")
		}
	}
	// The assistant's own words picked up by the microphone are ignored.
	n, _ := c.engine.Utterance()
	c.PatientTranscript(safety.Line("clinical", "en"), true)
	if m, _ := c.engine.Utterance(); m != n {
		t.Fatal("echo was treated as patient speech")
	}
}

func TestJudgeLinkCodeOpensBothPages(t *testing.T) {
	const code = "judge-code-0123456789"
	a := newApp(t, func(c *config.Config) { c.JudgeCode = code })
	if status, _ := a.get(a.login(code), "/api/staff/state"); status != 200 {
		t.Fatal("judge code should open the rep inbox, got", status)
	}
	off := newApp(t, nil)
	r, err := off.web.Client().Post(off.web.URL+"/api/login", "application/json", strings.NewReader(`{"code":""}`))
	if err != nil || r.StatusCode != 401 {
		t.Fatal("an empty code must be refused when no judge code is set", err)
	}
}
