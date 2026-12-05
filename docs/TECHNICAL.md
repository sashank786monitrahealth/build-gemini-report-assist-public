# Technical explanation

One Go service (Gin, `gorilla/websocket`, ADK for Go) serves the embedded Vue 3
interface, the API and the call socket.

```
patient page ──WebSocket──┐                      ┌── Gemini Live (voice agent, ADK)
rep inbox ────HTTPS───────┤  one Go service ─────┼── Gemini Flash (checker agent, ADK)
                          └──────────────────────┴── log folder
```

## Safety design

- Three voice modes (`VOICE_MODE`):
  - `natural` (default): Gemini speaks in its own words and its audio is streamed.
    Nothing plays before there is a transcript to screen. If the transcript shows
    unapproved wording, playback is cut, Gemini is muted, the clinical message is
    spoken by the application and the question goes to clinical review.
  - `verified`: Gemini audio is played only after its transcript matches an approved
    sentence (numbers identical, at most 6% of characters different).
  - `device`: Gemini audio is never played; the browser voice reads approved text.
- **Limit of `natural` mode:** the screen is a keyword list applied to a transcript that
  can lag or contain errors. A few unapproved words can be heard before the cut, and
  wording the list does not cover is not caught. Dates and times Gemini says are not
  checked; the entry cards on screen come from the application. Use `verified` where
  nothing unapproved may be heard.
- Clinical, urgent, handover, silence and limit messages are never worded by the live
  model. The application writes them; a text-to-speech model reads them in the same
  named voice (`GEMINI_VOICE`), and the audio is kept under `tts/` in the log folder.
  Its output is not transcribed back for checking. Without it the browser voice is used.
- So that callers can use their own words, the live model may read the diary lines
  (time and wording) of the current session and put up to three to the patient. It
  receives no strips, reports or other sessions, and the patient still has to confirm.
- Keyword rules run on the patient's words independently of the model.
- The model cannot confirm an entry before the patient speaks again, and has no save
  or approve action.
- The question is stored from the transcript, not from a model paraphrase.
- A correction supersedes the earlier selection and draft.
- Only a signed-in representative can approve. The draft version and session ownership
  are checked, and retries return the same request.
- Strips and reports are served only to the staff view and are never sent to a model.
- The checker agent can only make a review stricter.

## Records

```
local-data/
  calls.csv  budget.json
  drafts/<draft>.json  requests/<draft>.json
  rent_<rental_id>/<call_id>/call.json, transcript.jsonl, handoff.json
```

Transcripts are saved about every two seconds during a call and are never deleted by
the app. No audio is stored.

## Spend limits

Estimated from reported token usage, with audio not yet reported priced by duration.
Money is reserved before a call and settled after it. The Google bill is
authoritative; hosting and storage are not included.

## Known limits

- A dropped connection ends the call; the draft is kept. There is no resume.
- Telugu sentences are drafts needing native review. The urgent message (112) needs
  clinical approval. Routing guidance and glossary are unapproved drafts.
- Fixed messages use the browser voice, which sounds different from Gemini. Without a Telugu voice the caption is silent.
- Keyword rules can miss phrasings and can escalate more than needed.
- Speaker echo can be mistaken for speech; use headphones.
- Access codes are a demo gate, not identity or patient consent.
- The location of a model endpoint does not by itself fix where processing happens.
