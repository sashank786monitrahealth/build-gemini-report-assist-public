export async function api<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  const text = await res.text()
  const data = text ? JSON.parse(text) : {}
  if (!res.ok) throw Object.assign(new Error(data.error || `request failed (${res.status})`), { status: res.status })
  return data as T
}

export interface Session { rentalId: string; templateId: string; label: string; diary: { time: string; words: string }[] }
export interface Entry { episodeId: string; rentalId: string; templateId: string; row: string; words: string; localTime: string; hasStrip: boolean; concepts: string[] }
export interface Review { ruleId: string; rule: string; complete: boolean; missing: string[]; note?: string; by: string }
export interface Draft {
  id: string; callId: string; rentalId: string; templateId: string; version: number; status: string; urgent: boolean
  ruleId: string; reason: string; questions: string[]; entry: Entry | null; repNote: string; review: Review | null
  createdAt: string; requestId?: string; unsaved?: boolean
}
export interface Request { requestId: string; queue: string; approvedAt: string; evidence: string; stripLink?: string; reportLink: string; draft: Draft }
export interface Call {
  callId: string; rentalId: string; mode: string; start: string; end: string; languages: string[] | null; patientTurns: number
  tokensIn: number; tokensOut: number; estimatedCostUsd: number; endReason: string; escalation: string; requestIds: string[] | null
  responseLatencyMs: number[] | null; toolActions: string[] | null
}
export interface Spend { limitUsd: number; spentUsd: number; reservedUsd: number; remainingUsd: number; callLimitUsd: number; usdToInr: number }
export interface State {
  mode: string; active: Call[]; drafts: Draft[]; queue: Request[]; calls: Call[]; spend: Spend; spendError: string
  guidance: { version: string; status: string }; glossary: { version: string; status: string }; models: { live: string; checker: string }
}
