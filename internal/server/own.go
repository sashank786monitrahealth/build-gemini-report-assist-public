package server

import (
	"context"
	"encoding/base64"
	"time"
)

// The application's own messages (clinical, urgent, handover, silence, limits and
// fallbacks). They are spoken by the text-to-speech voice when there is one, so the
// caller hears a single voice, and by the browser voice otherwise.

func (c *callSession) gemini(id string, pcm []byte) {
	c.send(msg{"type": "voice", "id": id, "voice": "gemini", "audio": base64.StdEncoding.EncodeToString(pcm)})
}

// own supplies the audio for a line the browser is holding. With wait false it never
// delays the message, which matters when the call is about to end.
func (c *callSession) own(id, text string, wait bool) {
	tts := c.s.tts
	if tts == nil {
		c.device(id)
		return
	}
	if pcm, ok := tts.Cached(text); ok {
		c.gemini(id, pcm)
		return
	}
	if !wait {
		c.device(id)
	}
	send := c.send
	go func() {
		limit := 4 * time.Second
		if !wait {
			limit = 30 * time.Second // only prepares it for next time
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		pcm, err := tts.Fetch(ctx, text)
		switch {
		case !wait:
		case err != nil:
			send(msg{"type": "voice", "id": id, "voice": "device"})
		default:
			send(msg{"type": "voice", "id": id, "voice": "gemini", "audio": base64.StdEncoding.EncodeToString(pcm)})
		}
	}()
}

// ownLine shows a new application message and speaks it.
func (c *callSession) ownLine(id, text, lang, key string) {
	if c.s.tts == nil {
		c.send(msg{"type": "line", "id": id, "text": text, "lang": lang, "key": key, "voice": "device"})
		return
	}
	c.send(msg{"type": "line", "id": id, "text": text, "lang": lang, "key": key, "voice": "waiting"})
	// Only sentences with diary details can be new; they never end a call.
	c.own(id, text, key == "candidates" || key == "one" || key == "")
}
