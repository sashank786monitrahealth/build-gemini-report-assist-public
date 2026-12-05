<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, type Session } from '../api'
import { Voice, type Stream } from '../audio'

const props = defineProps<{ mode: string; silence: number; staff: boolean }>()
interface Bubble { key: string; who: 'you' | 'assistant'; text: string; urgent?: boolean }
interface Item { time: string; words: string }

const sessions = ref<Session[]>([])
const chosen = ref(0)
const lang = ref('en')
const phase = ref<'ready' | 'calling' | 'ended'>('ready')
const bubbles = ref<Bubble[]>([])
const candidates = ref<Item[]>([])
const selected = ref<Item | null>(null)
const typed = ref('')
const notice = ref('')
const micOn = ref(false)
const endInfo = ref<{ reason: string; draftSent: boolean } | null>(null)
const log = ref<HTMLElement>()

const voice = new Voice()
let ws: WebSocket | undefined
let queue: Promise<void> = Promise.resolve()
let generation = 0
const waiting = new Map<string, (v: { audio?: string }) => void>()
const early = new Map<string, { audio?: string }>()
const unplayed = new Set<string>()
let lastTyping = 0
const streams = new Map<string, Stream>() // Gemini speech arriving in pieces
const dropped = new Set<string>()

const questionNoted = ref(false)

// What the caller can say next. "say" is spoken or tapped; "means" explains it.
interface Line { say: string; means?: string }
const guide = computed<{ step: number; title: string; lines: Line[] }>(() => {
  const te = lang.value === 'te'
  if (questionNoted.value)
    return { step: 4, title: 'Your question is noted. Add anything else, or press "End call".', lines: te
      ? [{ say: 'Naaku team nunchi call kavali', means: 'I want a call from the team' }]
      : [{ say: 'Please ask someone to call me about it' }] }
  if (selected.value)
    return { step: 3, title: 'Ask your question about this entry.', lines: [{ say: 'Was this AF?', means: 'The assistant will not interpret it. It passes it to the clinical team.' }] }
  if (candidates.value.length > 1)
    return { step: 2, title: 'Say which entry you mean.', lines: te
      ? [{ say: 'Udayam kaadu, sayantram', means: 'Not the morning, the evening one' }]
      : [{ say: 'No, not morning, the evening one' }] }
  if (candidates.value.length === 1)
    return { step: 2, title: 'Is this the right entry?', lines: te ? [{ say: 'Avunu', means: 'Yes' }] : [{ say: 'Yes' }] }
  return { step: 1, title: 'Say which diary entry you mean: the date and what you felt.', lines: te
    ? [{ say: 'June 8 na naaku gunde fast ga kottukundi', means: 'On 8 June my heart was beating fast' }]
    : [{ say: 'On 8 June my heart was beating fast' }] }
})

function send(m: object) {
  if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(m))
}
async function scroll() {
  await nextTick()
  log.value?.scrollTo({ top: log.value.scrollHeight })
}
function finished(id: string) {
  if (unplayed.delete(id)) send({ type: 'playback_done', id })
}
function interrupt() {
  generation++
  voice.stop()
  waiting.forEach((resolve) => resolve({}))
  waiting.clear()
  streams.forEach((_, id) => dropped.add(id))
  streams.clear()
  ;[...unplayed].forEach(finished)
  queue = Promise.resolve()
}
// Lines are played strictly in order. A line may wait for checked model audio.
function enqueue(id: string, text: string, language: string, ready: Promise<{ audio?: string }>) {
  const mine = generation
  unplayed.add(id)
  queue = queue.then(async () => {
    const v = await ready
    if (mine !== generation) return
    await (v.audio ? voice.play(v.audio) : voice.say(text, language))
    finished(id)
  })
}

function speech(id: string, audio: string) {
  if (dropped.has(id)) return
  let s = streams.get(id)
  if (!s) {
    const mine = generation
    const created = (s = voice.openStream())
    streams.set(id, created)
    unplayed.add(id)
    queue = queue.then(async () => {
      if (mine !== generation) return
      await created.play()
      streams.delete(id)
      finished(id)
    })
  }
  s.push(audio)
}

function receive(m: any) {
  switch (m.type) {
    case 'line': {
      bubbles.value.push({ key: 'a' + bubbles.value.length, who: 'assistant', text: m.text, urgent: m.key === 'urgent' })
      const ready = m.voice === 'waiting'
        ? new Promise<{ audio?: string }>((resolve) => {
            const got = early.get(m.id)
            got ? resolve(got) : waiting.set(m.id, resolve)
          })
        : Promise.resolve({})
      enqueue(m.id, m.text, m.lang, ready)
      break
    }
    case 'voice': {
      const v = { audio: m.voice === 'gemini' ? m.audio : undefined }
      const resolve = waiting.get(m.id)
      resolve ? (waiting.delete(m.id), resolve(v)) : early.set(m.id, v)
      break
    }
    case 'caption': {
      const key = 'u' + m.id
      const found = bubbles.value.find((b) => b.key === key)
      found ? (found.text = m.text) : bubbles.value.push({ key, who: 'you', text: m.text })
      break
    }
    case 'state':
      candidates.value = m.candidates
      selected.value = m.selected
      questionNoted.value = m.questionNoted
      break
    case 'speech':
      speech(m.id, m.audio)
      break
    case 'speechtext': {
      const found = bubbles.value.find((b) => b.key === m.id)
      found ? (found.text = m.text) : bubbles.value.push({ key: m.id, who: 'assistant', text: m.text })
      break
    }
    case 'speechcut':
      bubbles.value = bubbles.value.filter((b) => b.key !== m.id)
      break
    case 'speechend':
      streams.get(m.id)?.close()
      break
    case 'interrupt':
      interrupt()
      break
    case 'notice':
      notice.value = m.message
      break
    case 'refused':
      notice.value = m.message
      cleanup('ready')
      break
    case 'ended':
      endInfo.value = m
      cleanup('ended')
      break
  }
  void scroll()
}

function cleanup(next: 'ready' | 'ended') {
  voice.stopMic()
  micOn.value = false
  phase.value = next
}

async function start() {
  const s = sessions.value[chosen.value]
  if (!s) return
  interrupt()
  early.clear()
  dropped.clear()
  bubbles.value = []
  candidates.value = []
  selected.value = null
  questionNoted.value = false
  notice.value = ''
  endInfo.value = null
  phase.value = 'calling'
  voice.context() // unlocked by this click
  const socket = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws/call`)
  ws = socket
  socket.onopen = async () => {
    send({ type: 'start', rentalId: s.rentalId, templateId: s.templateId, lang: lang.value })
    if (props.mode !== 'live') return
    try {
      voice.onFrame = (pcm) => socket.readyState === WebSocket.OPEN && socket.send(pcm)
      voice.onBargeIn = interrupt
      await voice.startMic()
      micOn.value = true
    } catch {
      notice.value = 'The microphone is not available. You can type instead.'
    }
  }
  socket.onmessage = (e) => receive(JSON.parse(e.data))
  socket.onclose = () => {
    if (socket === ws && phase.value === 'calling') {
      notice.value = 'The connection was lost and the call has ended. Anything you asked has been kept.'
      cleanup('ended')
    }
  }
}
function submit(text = typed.value) {
  if (!text.trim()) return
  interrupt()
  send({ type: 'text', text })
  typed.value = ''
}
function typing() {
  if (Date.now() - lastTyping > 1000) {
    lastTyping = Date.now()
    send({ type: 'typing' })
  }
}
function human() {
  interrupt()
  send({ type: 'human' })
}

onMounted(async () => {
  try {
    sessions.value = (await api<{ sessions: Session[] }>('/api/sessions')).sessions
  } catch (e) {
    notice.value = (e as Error).message
  }
})
onBeforeUnmount(() => {
  ws?.close()
  voice.stop()
  voice.stopMic()
})
</script>

<template>
  <section class="card phone">
    <template v-if="phase === 'ready'">
      <h2>Call about my report</h2>
      <p class="muted">You are a patient who wore a heart monitor and kept a diary. Call to ask about one entry.</p>
      <ol class="how">
        <li>Pick a diary entry below and describe it <b>your own way</b>. For example: 8 June, heart beating fast.</li>
        <li>If more than one matches, say which you mean, for example the <b>evening</b> one.</li>
        <li>Ask a question, for example <b>“Was this AF?”</b></li>
        <li>End the call. The representative reviews it in the <b>Rep inbox</b>.</li>
      </ol>
      <p class="muted">There is no hurry: the call waits {{ silence }} seconds for you. Each step shows what you can say.</p>
      <label>Demo caller
        <select v-model="chosen"><option v-for="(s, i) in sessions" :key="s.rentalId" :value="i">{{ s.label }}</option></select>
      </label>
      <div class="diary">
        <small>This demo patient's diary. Ask about any line, in your own words.</small>
        <p v-for="d in sessions[chosen]?.diary ?? []" :key="d.time"><b>{{ d.time }}</b> “{{ d.words }}”</p>
      </div>
      <label>Language
        <select v-model="lang"><option value="en">English</option><option value="te">తెలుగు + English</option></select>
      </label>
      <p class="consent">Demo call. A transcript is saved. Don't share real personal or health details.</p>
      <button class="primary big" :disabled="!sessions.length" @click="start">Start call</button>
    </template>

    <template v-else>
      <div class="status">
        <span v-if="phase === 'calling'" class="dot"></span>
        {{ phase === 'calling' ? (micOn ? 'Listening. Headphones work best.' : 'Call open. Type below.') : 'Call ended' }}
      </div>
      <div ref="log" class="log" aria-live="polite">
        <p v-for="b in bubbles" :key="b.key" class="bubble" :class="[b.who, { urgent: b.urgent }]">{{ b.text }}</p>
      </div>
      <div v-if="phase === 'calling' && selected" class="entry chosen"><small>Confirmed entry</small><b>{{ selected.time }}</b>“{{ selected.words }}”</div>
      <div v-else-if="phase === 'calling' && candidates.length" class="entries">
        <div v-for="(c, i) in candidates" :key="c.time" class="entry"><small>Entry {{ i + 1 }}</small><b>{{ c.time }}</b>“{{ c.words }}”</div>
      </div>
      <template v-if="phase === 'calling'">
        <details>
          <summary>The patient's diary</summary>
          <div class="diary"><p v-for="d in sessions[chosen]?.diary ?? []" :key="d.time"><b>{{ d.time }}</b> “{{ d.words }}”</p></div>
        </details>
        <div class="guide" aria-live="polite">
          <small>Step {{ guide.step }} of 4</small>
          <b>{{ guide.title }}</b>
          <p class="muted">{{ micOn ? 'Say it any way you like. You can interrupt. One example:' : 'Tap a line to send it, or type your own.' }}</p>
          <template v-for="l in guide.lines" :key="l.say">
            <p v-if="micOn" class="example">“{{ l.say }}”</p>
            <button v-else class="chip" @click="submit(l.say)">“{{ l.say }}”</button>
            <small v-if="l.means" class="means">{{ l.means }}</small>
          </template>
        </div>
        <form class="row" @submit.prevent="submit()">
          <input v-model="typed" maxlength="500" placeholder="Or type here" aria-label="Type your message" @input="typing" />
          <button>Send</button>
        </form>
        <div class="row">
          <button @click="human">Talk to a person</button>
          <button class="danger" @click="send({ type: 'hangup' })">End call</button>
        </div>
      </template>
      <template v-else>
        <p v-if="endInfo?.draftSent">Your question was passed to the team for review.</p>
        <p v-if="endInfo" class="muted">Reason: {{ endInfo.reason }}</p>
        <p v-if="staff && endInfo?.draftSent"><a class="next" href="/inbox">Next: review it in the Rep inbox →</a></p>
        <button class="primary" @click="phase = 'ready'; notice = ''">New call</button>
      </template>
    </template>
    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
  </section>
</template>
