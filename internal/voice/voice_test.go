package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/auth"
	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"upbeat-report-assist/internal/config"
)

type staticToken struct{}

func (staticToken) Token(context.Context) (*auth.Token, error) {
	return &auth.Token{Value: "test", Expiry: time.Now().Add(time.Hour)}, nil
}

type recorder struct {
	mu   sync.Mutex
	got  []string
	done chan struct{}
	once sync.Once
}

func (r *recorder) add(s string) { r.mu.Lock(); r.got = append(r.got, s); r.mu.Unlock() }

func (r *recorder) FindEntries(a FindArgs) Reply {
	r.add("tool:find:" + a.DayPart)
	return Reply{Outcome: "one", Say: "Approved words.", Instruction: "Speak the say text exactly."}
}
func (r *recorder) ChooseEntry(ChooseArgs) Reply       { return Reply{} }
func (r *recorder) RecordQuestion() Reply              { return Reply{} }
func (r *recorder) ListDiary() Reply                   { return Reply{} }
func (r *recorder) OfferEntries(OfferArgs) Reply       { return Reply{} }
func (r *recorder) SendToClinicalReview() Reply        { return Reply{} }
func (r *recorder) PatientTranscript(t string, f bool) { r.add("heard:" + t) }
func (r *recorder) ModelAudio(b []byte)                { r.add("audio") }
func (r *recorder) ModelTranscript(t string, f bool)   { r.add("spoke:" + t) }
func (r *recorder) TurnComplete()                      { r.add("turn"); r.once.Do(func() { close(r.done) }) }
func (r *recorder) Interrupted()                       {}
func (r *recorder) Failed(err error)                   { r.add("failed:" + err.Error()) }
func (r *recorder) Usage(u *genai.GenerateContentResponseUsageMetadata) {
	if u != nil {
		r.add("usage")
	}
}

// A local stand-in for the Live endpoint checks the ADK wiring: setup, tool
// execution and reply, transcripts, audio, usage and audio upload.
func TestADKLiveWiring(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	up := websocket.Upgrader{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ws, err := up.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		write := func(s string) { _ = ws.WriteMessage(websocket.TextMessage, []byte(s)) }
		for {
			_, b, err := ws.ReadMessage()
			if err != nil {
				return
			}
			s := string(b)
			mu.Lock()
			seen = append(seen, s)
			mu.Unlock()
			switch {
			case strings.Contains(s, `"setup"`):
				write(`{"setupComplete":{}}`)
			case strings.Contains(s, `audio/pcm`):
				write(`{"serverContent":{"inputTranscription":{"text":"8 June evening"}}}`)
				write(`{"toolCall":{"functionCalls":[{"id":"1","name":"find_entries","args":{"day_part":"evening"}}]}}`)
			case strings.Contains(s, `toolResponse`) || strings.Contains(s, `tool_response`):
				audio := base64.StdEncoding.EncodeToString(make([]byte, 480))
				write(`{"serverContent":{"modelTurn":{"role":"model","parts":[{"inlineData":{"mimeType":"audio/pcm;rate=24000","data":"` + audio + `"}}]}}}`)
				write(`{"serverContent":{"outputTranscription":{"text":"Approved words."}}}`)
				write(`{"serverContent":{"turnComplete":true},"usageMetadata":{"promptTokenCount":10,"responseTokenCount":5}}`)
			}
		}
	}))
	defer srv.Close()
	// The SDK dials with the default WebSocket dialer; trust the test certificate for this test only.
	old := websocket.DefaultDialer.TLSClientConfig
	websocket.DefaultDialer.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
	defer func() { websocket.DefaultDialer.TLSClientConfig = old }()

	cfg, err := config.Parse(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	l, err := newLive(context.Background(), cfg, &genai.ClientConfig{Backend: genai.BackendVertexAI, Project: "test", Location: "asia-south1",
		Credentials: auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: staticToken{}}),
		HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta1", BaseURL: srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{done: make(chan struct{})}
	c, err := l.Connect(context.Background(), "CALL-test", r, r)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Audio(make([]byte, 3200))
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(r.got, "|")
	for _, want := range []string{"heard:8 June evening", "tool:find:evening", "audio", "spoke:Approved words.", "usage", "turn"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	all := strings.Join(seen, "\n")
	for _, want := range []string{"gemini-3.8-live", "find_entries", "choose_entry", "record_question", "send_to_clinical_review", "Approved words.", "inputAudioTranscription"} {
		if !strings.Contains(all, want) {
			t.Errorf("not sent to the model: %q", want)
		}
	}
	if strings.Contains(all, `"save`) || strings.Contains(all, "approve") {
		t.Error("the model must have no save or approve tool")
	}
	if len(seen) > 0 && !json.Valid([]byte(seen[0])) {
		t.Error("setup message is not JSON")
	}
	if t.Failed() {
		t.Log(all)
	}
}
