<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from './api'
import CallPage from './components/CallPage.vue'
import RepPage from './components/RepPage.vue'

const inbox = location.pathname.startsWith('/inbox')
const role = ref<string | null>(null)
const mode = ref('')
const code = ref('')
const error = ref('')
const silence = ref(30)

async function refresh() {
  const me = await api<{ role: string; mode: string; silenceSeconds: number }>('/api/me')
  silence.value = me.silenceSeconds
  role.value = me.role
  mode.value = me.mode
}
async function login() {
  error.value = ''
  try {
    await api('/api/login', { code: code.value })
    code.value = ''
    await refresh()
  } catch (e) {
    error.value = (e as Error).message
  }
}
const allowed = () => (inbox ? role.value === 'staff' : !!role.value)
// A judge link carries its code after "#", which browsers do not send in the page request.
// It is removed from the address bar before anything else happens.
async function start() {
  const link = location.hash.match(/^#judge=([A-Za-z0-9_-]+)$/)
  if (link) {
    history.replaceState(null, '', location.pathname)
    code.value = link[1]!
    await login()
    if (error.value) await refresh()
  } else await refresh()
}
onMounted(() => start().catch(() => (error.value = 'The server cannot be reached.')))
</script>

<template>
  <header>
    <strong>upBeat Report Assist</strong>
    <span class="tag">Demo, synthetic data</span>
    <span v-if="mode === 'fixture'" class="tag warn">Fixture mode: no Gemini</span>
    <nav>
      <a href="/" :class="{ on: !inbox }">Patient call</a>
      <a href="/inbox" :class="{ on: inbox }">Rep inbox</a>
    </nav>
  </header>
  <main>
    <p v-if="role === null">{{ error || 'Loading…' }}</p>
    <form v-else-if="!allowed()" class="card narrow" @submit.prevent="login">
      <h2>{{ inbox ? 'Staff access code' : 'Access code' }}</h2>
      <p class="muted" v-if="mode !== 'fixture'">Judges: please open the judge link from the submission form. It signs you in.</p>
      <p class="muted" v-else>Local defaults: <code>demo</code> for the call page, <code>staff</code> for the rep inbox.</p>
      <input v-model="code" type="password" autocomplete="off" aria-label="Access code" />
      <button class="primary">Continue</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
    <RepPage v-else-if="inbox" />
    <CallPage v-else :mode="mode" :silence="silence" :staff="role === 'staff'" />
  </main>
</template>
