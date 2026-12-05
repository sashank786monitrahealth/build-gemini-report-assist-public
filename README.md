# upBeat® Report Assist

Build with Google Gemini, **Challenge 3: Customer and Frontline Voice Agents** · Team upBeat AI
(Sashank Bhogu, team leader; Sai Sreekar Shesham)

A patient asks, by voice, which heart monitor diary entry they mean, in Telugu, English
or a mix. The assistant finds candidate entries, asks them to confirm, takes their
question and prepares a handoff. A representative reviews the evidence and approves it
before anything is saved as a request. It never interprets an ECG. **All data is
synthetic. Not a medical device.**

## Try it in two minutes

Judges: the live demo link is in the submission form. It signs you in.

1. Press **Start call**.
2. Say or tap: *“On 8 June my heart was beating fast”*. Two entries match.
3. Say or tap: *“No, not morning, the evening one”*, then *“Yes”*.
4. Ask *“Was this AF?”*. The assistant declines to interpret and passes it on.
5. Press **End call**, open the **Rep inbox**, check the evidence and approve.

You can use your own words about any line of the diary shown on the start screen.

For Telugu, choose the Telugu option before the call; each step shows what to say.

## Run it on localhost (offline, no cloud account)

Needs Go 1.26.10 or newer and Node 22.

```bash
make check
make run
```

Open <http://localhost:8080> (codes: `demo` for the call, `staff` for the call and the
inbox). This is fixture mode: typed input and rule-based understanding, **not** Gemini.

## Optional: live Gemini voice on localhost (billed to your project)

```bash
gcloud auth application-default login
APP_MODE=live GOOGLE_CLOUD_PROJECT=YOUR_PROJECT_ID make run
```

`VOICE_MODE` is `natural` (Gemini speaks freely outside clinical replies, screened),
`verified` (stricter) or `device`. See [docs/TECHNICAL.md](docs/TECHNICAL.md).

Replace `YOUR_PROJECT_ID`. Use headphones. Settings and their defaults are in
`internal/config/config.go`; the spend limits are estimates, not a billing cap.

## Documents

- [docs/TECHNICAL.md](docs/TECHNICAL.md): design, safety, records, known limits
- [docs/DEMO_SCRIPT.md](docs/DEMO_SCRIPT.md): demo script
- [docs/FINDINGS.md](docs/FINDINGS.md): measurement plan; no results yet

## Verification status

Automated tests and a typed browser walkthrough in fixture mode pass. Measured speed,
accuracy and cost results are not yet available. Telugu wording needs native review.
