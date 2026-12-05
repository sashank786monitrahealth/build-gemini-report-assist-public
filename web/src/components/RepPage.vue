<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { api, type Draft, type Request, type State } from '../api'

const state = ref<State | null>(null)
const tab = ref<'inbox' | 'queue' | 'calls'>('inbox')
const picked = ref('')
const notes = reactive<Record<string, string>>({})
const unresolvedOk = reactive<Record<string, boolean>>({})
const details = ref(false)
const busy = ref(false)
const error = ref('')
const offline = ref('')
const saved = ref<Request | null>(null)
const transcript = ref<{ speaker: string; text: string }[]>([])
let timer: number | undefined
let stopped = false

const open = computed(() => state.value?.drafts.filter((d) => d.status === 'pending') ?? [])
const draft = computed<Draft | undefined>(() => open.value.find((d) => d.id === picked.value) ?? (saved.value ? undefined : open.value[0]))
const callOf = computed(() => state.value?.calls.find((c) => c.callId === draft.value?.callId))
const money = (usd: number) => `$${usd.toFixed(2)} (₹${Math.round(usd * (state.value?.spend.usdToInr ?? 93))})`
const median = (v: number[] | null | undefined) => (v?.length ? [...v].sort((a, b) => a - b)[Math.floor(v.length / 2)] + ' ms' : 'not measured')

async function poll() {
  // A hidden tab stops asking to save work.
  if (document.hidden && state.value) {
    if (!stopped) timer = window.setTimeout(poll, 2000)
    return
  }
  try {
    state.value = await api<State>('/api/staff/state')
    offline.value = ''
  } catch (e) {
    offline.value = (e as Error).message
  }
  if (!stopped) timer = window.setTimeout(poll, 2000)
}
function pick(id: string) {
  picked.value = id
  saved.value = null
  error.value = ''
  transcript.value = []
}
async function approve(d: Draft) {
  busy.value = true
  error.value = ''
  try {
    saved.value = await api<Request>(`/api/staff/drafts/${d.id}/approve`, { version: d.version, repNote: notes[d.id] ?? '', saveUnresolved: !!unresolvedOk[d.id] })
    picked.value = ''
    state.value = await api<State>('/api/staff/state')
  } catch (e) {
    picked.value = d.id
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
async function dismiss(d: Draft) {
  if (!confirm('Dismiss this draft without saving a request?')) return
  try {
    await api(`/api/staff/drafts/${d.id}/dismiss`, {})
    picked.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
async function loadTranscript(callId: string) {
  const res = await fetch(`/api/staff/transcript/${callId}`)
  const text = res.ok ? await res.text() : ''
  transcript.value = text.split('\n').filter(Boolean).map((l) => JSON.parse(l))
}
const strip = (d: Draft) => `/api/staff/strip/${d.rentalId}/${d.templateId}/${d.entry!.episodeId}`
const report = (d: Draft) => `/api/staff/report/${d.rentalId}/${d.templateId}`
const action = (d: Draft) => (d.entry === null ? 'Save as Evidence unresolved' : d.ruleId === 'CX-ROUTE-01' ? 'Approve and send to CX team' : 'Approve and send to clinician')

onMounted(poll)
onBeforeUnmount(() => {
  stopped = true
  clearTimeout(timer)
})
</script>

<template>
  <p v-if="offline" class="error">Cannot refresh: {{ offline }}</p>
  <p v-if="!state">Loading…</p>
  <template v-else>
    <div class="bar">
      <div class="tabs">
        <button :class="{ on: tab === 'inbox' }" @click="tab = 'inbox'">Inbox ({{ open.length }})</button>
        <button :class="{ on: tab === 'queue' }" @click="tab = 'queue'">Reviewer queue ({{ state.queue.length }})</button>
        <button :class="{ on: tab === 'calls' }" @click="tab = 'calls'">Calls and spend</button>
      </div>
      <label class="toggle"><input v-model="details" type="checkbox" /> Show details</label>
    </div>
    <p v-if="state.spendError" class="error">{{ state.spendError }}</p>

    <template v-if="tab === 'inbox'">
      <div v-for="c in state.active" :key="c.callId" class="banner">
        A call is in progress. You don't need to do anything.
        <ul v-if="details" class="mono"><li v-for="(a, i) in c.toolActions ?? []" :key="i">{{ a }}</li></ul>
      </div>
      <div v-if="open.some((d) => d.urgent)" class="banner alert" role="alert">Possible urgent symptom reported. Follow your urgent contact process now.</div>
      <div class="split">
        <aside>
          <p v-if="!open.length" class="muted">Nothing waiting for review.</p>
          <button v-for="d in open" :key="d.id" class="item" :class="{ on: draft?.id === d.id, urgent: d.urgent }" @click="pick(d.id)">
            <b>{{ d.reason }}</b><span>“{{ d.questions[d.questions.length - 1] }}”</span><small>Session {{ d.rentalId }}</small>
          </button>
        </aside>

        <section v-if="saved" class="card">
          <h2>Saved: {{ saved.requestId }}</h2>
          <p>Sent to the <b>{{ saved.queue }}</b> queue. Evidence {{ saved.evidence }}.</p>
          <button class="primary" @click="saved = null; tab = 'queue'">Open reviewer queue</button>
        </section>
        <section v-else-if="draft" class="card">
          <p class="reason" :class="{ urgent: draft.urgent }">{{ draft.reason }}</p>
          <h3>Patient asked</h3>
          <blockquote v-for="(q, i) in draft.questions" :key="i">“{{ q }}”</blockquote>
          <h3>Confirmed diary entry</h3>
          <template v-if="draft.entry">
            <p><b>{{ draft.entry.localTime }}</b><br />“{{ draft.entry.words }}”</p>
            <img v-if="draft.entry.hasStrip" class="strip" :src="strip(draft)" alt="ECG strip for the confirmed entry (synthetic)" />
            <p v-else class="missing">The ECG strip for this entry is missing. The diary reference is kept.</p>
          </template>
          <p v-else class="missing">Evidence unresolved: no diary entry was confirmed.</p>
          <p><a :href="report(draft)" target="_blank" rel="noopener">Open source report</a></p>
          <p v-if="draft.review" class="review">
            <b>{{ draft.review.complete ? 'Handoff complete' : 'Missing: ' + draft.review.missing.join(', ') }}</b><br />
            {{ draft.review.ruleId }}: {{ draft.review.rule }} <small>({{ state.guidance.status }})</small>
            <template v-if="draft.review.note"><br />{{ draft.review.note }}</template>
            <br /><small>Checked by {{ draft.review.by }}</small>
          </p>
          <label>Your note (optional)<textarea v-model="notes[draft.id]" maxlength="2000" rows="2"></textarea></label>
          <label v-if="!draft.entry" class="toggle"><input v-model="unresolvedOk[draft.id]" type="checkbox" /> I want to save this with evidence unresolved</label>
          <p v-if="draft.unsaved" class="error">This draft has not been written to storage yet. It is kept here.</p>
          <p v-if="error" class="error" role="alert">{{ error }}</p>
          <div class="row">
            <button class="primary big" :disabled="busy || (!draft.entry && !unresolvedOk[draft.id])" @click="approve(draft)">{{ busy ? 'Saving…' : action(draft) }}</button>
            <button @click="dismiss(draft)">Dismiss</button>
          </div>
          <div v-if="details" class="mono">
            <p>Draft {{ draft.id }} v{{ draft.version }} · call {{ draft.callId }}<br />
              <template v-if="draft.entry">Rental {{ draft.rentalId }} · template {{ draft.templateId }} · episode {{ draft.entry.episodeId }}<br /></template>
              Glossary v{{ state.glossary.version }} ({{ state.glossary.status }})<br />
              Median response time: {{ median(callOf?.responseLatencyMs) }}</p>
            <ul><li v-for="(a, i) in callOf?.toolActions ?? []" :key="i">{{ a }}</li></ul>
            <button @click="loadTranscript(draft.callId)">Load transcript</button>
            <p v-for="(l, i) in transcript" :key="i"><b>{{ l.speaker }}:</b> {{ l.text }}</p>
          </div>
        </section>
      </div>
    </template>

    <section v-else-if="tab === 'queue'" class="card">
      <h2>Reviewer queue</h2>
      <p v-if="!state.queue.length" class="muted">No approved requests yet.</p>
      <article v-for="r in state.queue" :key="r.requestId" class="request">
        <p><b>{{ r.requestId }}</b> <span class="tag">{{ r.queue }}</span> <span v-if="r.evidence === 'unresolved'" class="tag warn">Evidence unresolved</span></p>
        <p>{{ r.draft.reason }}: “{{ r.draft.questions.join('” “') }}”</p>
        <p v-if="r.draft.entry">{{ r.draft.entry.localTime }} · “{{ r.draft.entry.words }}” <span v-if="!r.stripLink" class="tag warn">Strip missing</span></p>
        <p v-if="r.draft.repNote">Rep note: {{ r.draft.repNote }}</p>
        <p><a v-if="r.stripLink" :href="r.stripLink" target="_blank" rel="noopener">ECG strip</a> <a :href="r.reportLink" target="_blank" rel="noopener">Source report</a></p>
      </article>
    </section>

    <section v-else class="card">
      <h2>Calls and spend</h2>
      <p>Spent {{ money(state.spend.spentUsd) }} of {{ money(state.spend.limitUsd) }} · reserved {{ money(state.spend.reservedUsd) }} · remaining {{ money(state.spend.remainingUsd) }} · per call {{ money(state.spend.callLimitUsd) }}</p>
      <p class="muted">Estimates from reported token usage. The Google Cloud bill is authoritative. Mode: {{ state.mode }}.</p>
      <div class="scroll">
        <table>
          <thead><tr><th>Started</th><th>Session</th><th>Turns</th><th>Est. cost</th><th>Median response</th><th>Ended because</th><th>Escalation</th></tr></thead>
          <tbody>
            <tr v-for="c in state.calls" :key="c.callId">
              <td>{{ new Date(c.start).toLocaleString('en-IN', { timeZone: 'Asia/Kolkata' }) }}</td><td>{{ c.rentalId }}</td><td>{{ c.patientTurns }}</td>
              <td>${{ c.estimatedCostUsd.toFixed(4) }}</td><td>{{ median(c.responseLatencyMs) }}</td><td>{{ c.endReason || 'in progress' }}</td><td>{{ c.escalation || '-' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </template>
</template>
