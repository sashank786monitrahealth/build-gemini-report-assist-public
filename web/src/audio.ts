// Microphone capture, playback of Gemini audio (whole or streamed), and the device voice for fixed lines.
export interface Stream { push(b64: string): void; close(): void; play(): Promise<void> }
export class Voice {
  private ctx?: AudioContext
  private stream?: MediaStream
  private sources = new Set<AudioBufferSourceNode>()
  private current = 0
  private loud = 0
  speaking = false
  onFrame: (pcm: ArrayBuffer) => void = () => {}
  onBargeIn: () => void = () => {}

  async startMic() {
    this.stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } })
    const ctx = this.context()
    await ctx.audioWorklet.addModule('/pcm-worklet.js')
    const node = new AudioWorkletNode(ctx, 'pcm16')
    node.port.onmessage = (e: MessageEvent<ArrayBuffer>) => {
      const s = new Int16Array(e.data)
      let sum = 0
      for (let i = 0; i < s.length; i++) sum += (s[i] / 32768) ** 2
      this.loud = Math.sqrt(sum / s.length) > 0.08 ? this.loud + 1 : 0
      if (this.speaking && this.loud >= 3) this.onBargeIn()
      this.onFrame(e.data)
    }
    ctx.createMediaStreamSource(this.stream).connect(node)
  }

  context() {
    this.ctx ??= new AudioContext()
    void this.ctx.resume()
    return this.ctx
  }

  private buffer(b64: string) {
    const bin = atob(b64)
    const bytes = new Uint8Array(bin.length)
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
    const pcm = new Int16Array(bytes.buffer, 0, bytes.length >> 1)
    const buf = this.context().createBuffer(1, Math.max(1, pcm.length), 24000)
    const ch = buf.getChannelData(0)
    for (let i = 0; i < pcm.length; i++) ch[i] = pcm[i] / 32768
    return buf
  }

  private source(buf: AudioBuffer, at: number, done: () => void) {
    const ctx = this.context()
    const src = ctx.createBufferSource()
    src.buffer = buf
    src.connect(ctx.destination)
    src.onended = () => {
      this.sources.delete(src)
      done()
    }
    this.sources.add(src)
    src.start(at)
  }

  /** Plays base64 16-bit 24 kHz mono audio. */
  play(b64: string): Promise<void> {
    const buf = this.buffer(b64)
    return this.track((done) => this.source(buf, 0, done), buf.duration * 1000 + 1500)
  }

  /** Audio that arrives in pieces. Pieces are queued back to back once play() is called. */
  openStream(): Stream {
    const waiting: string[] = []
    let started = false, closed = false, pending = 0, at = 0
    let finish = () => {}
    const check = () => started && closed && pending === 0 && finish()
    const schedule = (b64: string) => {
      const buf = this.buffer(b64)
      at = Math.max(this.context().currentTime + 0.05, at)
      pending++
      this.source(buf, at, () => { pending--; check() })
      at += buf.duration
    }
    return {
      push: (b64) => (started ? schedule(b64) : void waiting.push(b64)),
      close: () => { closed = true; check() },
      play: () => this.track((done) => {
        finish = done
        started = true
        waiting.splice(0).forEach(schedule)
        check()
      }, 90000),
    }
  }

  /** Reads fixed application text with the device's own voice. */
  say(text: string, lang: string): Promise<void> {
    const synth = window.speechSynthesis
    const want = lang === 'te' ? 'te' : 'en'
    const voices = synth?.getVoices() ?? []
    const voice = voices.find((v) => v.lang.toLowerCase().startsWith(want + '-in')) ?? voices.find((v) => v.lang.toLowerCase().startsWith(want))
    const readable = Math.min(12000, 1200 + text.length * 55)
    // Without a suitable voice the caption stays on screen long enough to read.
    if (!synth || (want === 'te' && !voice)) return this.track(() => {}, readable)
    return this.track((done) => {
      const u = new SpeechSynthesisUtterance(text)
      u.lang = want + '-IN'
      if (voice) u.voice = voice
      u.onend = done
      u.onerror = done
      synth.speak(u)
    }, readable + 4000)
  }

  private track(start: (done: () => void) => void, limitMs: number): Promise<void> {
    const mine = ++this.current
    this.speaking = true
    return new Promise((resolve) => {
      let finished = false
      const done = () => {
        if (finished) return
        finished = true
        clearTimeout(timer)
        clearInterval(watch)
        if (mine === this.current) this.speaking = false
        resolve()
      }
      const timer = setTimeout(done, limitMs)
      const watch = setInterval(() => mine !== this.current && done(), 80)
      start(done)
    })
  }

  stop() {
    this.current++
    this.speaking = false
    this.sources.forEach((src) => {
      try { src.stop() } catch { /* already stopped */ }
    })
    this.sources.clear()
    window.speechSynthesis?.cancel()
  }

  stopMic() {
    this.stream?.getTracks().forEach((t) => t.stop())
    this.stream = undefined
  }
}
