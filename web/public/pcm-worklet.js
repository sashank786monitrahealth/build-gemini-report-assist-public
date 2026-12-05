// Converts microphone audio to 16 kHz 16-bit mono frames of about 100 ms.
class PCM16 extends AudioWorkletProcessor {
  constructor() {
    super()
    this.ratio = sampleRate / 16000
    this.pos = 0
    this.sum = 0
    this.n = 0
    this.out = new Int16Array(1600)
    this.len = 0
  }
  process(inputs) {
    const ch = inputs[0] && inputs[0][0]
    if (!ch) return true
    for (let i = 0; i < ch.length; i++) {
      this.sum += ch[i]
      this.n++
      this.pos++
      if (this.pos >= this.ratio) {
        this.pos -= this.ratio
        const v = Math.max(-1, Math.min(1, this.sum / this.n))
        this.out[this.len++] = v * 32767
        this.sum = 0
        this.n = 0
        if (this.len === this.out.length) {
          this.port.postMessage(this.out.buffer.slice(0))
          this.len = 0
        }
      }
    }
    return true
  }
}
registerProcessor('pcm16', PCM16)
