package server

import (
	"encoding/base64"
	"fmt"
	"time"

	"upbeat-report-assist/internal/call"
	"upbeat-report-assist/internal/safety"
)

// Natural voice mode: Gemini speaks in its own words and its audio is streamed.
// The application still owns every action. It speaks clinical, urgent, handover,
// silence and limit messages itself, muting Gemini, and it cuts Gemini off when the
// transcript of its speech contains wording it must not use.
//
// All methods here are called with c.mu held.

type stream struct {
	id    string
	text  string
	line  int      // index into lines, -1 until there is text
	held  [][]byte // audio waiting for the first transcript
	bytes int      // audio sent to the browser
	began time.Time
}

const maxHeldAudio = 48000 * 20 // 20 seconds of 24 kHz PCM

func (c *callSession) natural() bool { return c.live != nil && c.s.cfg.VoiceMode == "natural" }

func (c *callSession) openStream() *stream {
	if c.stream == nil {
		c.lineNo++
		c.stream = &stream{id: fmt.Sprint("g", c.lineNo), line: -1}
	}
	return c.stream
}

// mute silences Gemini until the patient starts saying something else.
func (c *callSession) mute() {
	c.muted, c.pending = true, nil
	if s := c.stream; s != nil {
		c.stream = nil
		delete(c.outstanding, s.id)
		c.keep(s)
		c.send(msg{"type": "interrupt"})
	}
}

func (c *callSession) keep(s *stream) {
	if s.text != "" {
		c.remember(s.text)
	}
}

func (c *callSession) sendAudio(s *stream, pcm []byte) {
	if s.bytes == 0 {
		s.began = time.Now()
		c.latency()
	}
	s.bytes += len(pcm)
	c.turnSpoke = true
	c.outstanding[s.id] = time.Now().Add(60 * time.Second)
	c.send(msg{"type": "speech", "id": s.id, "audio": base64.StdEncoding.EncodeToString(pcm)})
}

func (c *callSession) naturalAudio(pcm []byte) {
	if c.muted || c.ended {
		return
	}
	s := c.openStream()
	c.pending = nil // Gemini is delivering; no fallback needed
	if s.text != "" {
		c.sendAudio(s, pcm)
		return
	}
	// Nothing is played before there is a transcript to screen.
	held := 0
	for _, h := range s.held {
		held += len(h)
	}
	if held+len(pcm) <= maxHeldAudio {
		s.held = append(s.held, append([]byte(nil), pcm...))
	}
}

func (c *callSession) naturalTranscript(text string, final bool) {
	if c.muted || c.ended {
		return
	}
	s := c.openStream()
	if final {
		s.text = text
	} else {
		s.text += text
	}
	if safety.UnapprovedSpeech(s.text) {
		c.cut(s)
		return
	}
	if s.line < 0 {
		s.line = c.log("assistant", s.text, "gemini-speech")
	} else {
		c.lines[s.line].Text, c.dirty = s.text, true
	}
	c.send(msg{"type": "speechtext", "id": s.id, "text": s.text})
	for _, h := range s.held {
		c.sendAudio(s, h)
	}
	s.held = nil
}

// cut stops Gemini mid-sentence and replaces what it was saying with the approved clinical message.
func (c *callSession) cut(s *stream) {
	if s.line < 0 {
		s.line = c.log("assistant", s.text, "gemini-speech-cut")
	} else {
		c.lines[s.line].Text, c.lines[s.line].Source = s.text, "gemini-speech-cut"
	}
	c.send(msg{"type": "speechcut", "id": s.id})
	c.action("Gemini speech cut: unapproved wording")
	c.mute()
	n, _ := c.engine.Utterance()
	if n == 0 { // cut during the greeting
		c.speak(c.engine.Greeting().Say, false)
		return
	}
	res := c.engine.Escalate(c.ctx())
	c.consumed = n
	if len(res.Say) == 0 {
		res.Say = []call.Say{{Key: "clinical", Text: safety.Line("clinical", c.engine.Lang), Lang: c.engine.Lang, Fixed: true}}
	}
	c.apply(res, false)
}

func (c *callSession) endStream() {
	s := c.stream
	if s == nil {
		return
	}
	c.stream = nil
	c.keep(s)
	if s.bytes == 0 {
		return // never transcribed, so never played
	}
	length := time.Duration(s.bytes) * time.Second / 48000
	c.outstanding[s.id] = s.began.Add(length + 5*time.Second)
	c.send(msg{"type": "speechend", "id": s.id})
}

func (c *callSession) naturalTurnComplete() {
	c.utterOpen = false
	c.release()
	c.endStream()
	spoke := c.turnSpoke
	c.turnSpoke = false
	if !c.toolInTurn && c.pending == nil && c.endAfter == "" && !c.muted {
		n, _ := c.engine.Utterance()
		if c.finalAt == n && c.consumed < n {
			// Gemini chose no action, so the application does. If Gemini already
			// replied, only the records and the screen are updated.
			if spoke {
				if res, err := c.engine.Interpret(c.ctx()); err != nil {
					c.problem(err)
				} else {
					c.consumed = n
					if res.Status != "" {
						c.action("application rules → %s", res.Status)
					}
					c.publish()
				}
			} else {
				c.interpret()
			}
		}
	}
	c.toolInTurn = false
}
