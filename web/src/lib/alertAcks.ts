// Overview alert acks (#656). The server stores each user's acks as opaque
// key/fingerprint pairs; this module computes both in the browser. A
// single-object alert is read while its current fingerprint equals the stored
// one, so a state change makes it reappear. Aggregate alerts store a
// finished_at watermark instead and count only hits that finished after it.
// Fingerprints never carry raw error text: errors are FNV-1a hashed.

/** Mirrors the server's key validation; alerts with other keys stay unackable. */
export const ALERT_KEY_PATTERN = /^[A-Za-z0-9._:-]{1,128}$/

// Ids starting with "x:" or "u:" are encoded too, so a literal id can never
// equal an encoded one.
const SAFE_KEY_ID = /^(?!x:|u:)[A-Za-z0-9._:-]*$/
// A lone surrogate is not valid UTF-16 text; TextEncoder would turn every one
// into U+FFFD and make different ids share a key.
const LONE_SURROGATE = /\p{Cs}/u

// alertKey builds an alert's ack key. An id made only of key-safe characters
// is used as is, so keys stored by earlier versions stay valid. Any other id
// (for example a provider id with "/" or spaces) is replaced by "x:" plus the
// hex of its UTF-8 bytes, which is key-safe and injective. An id with a lone
// surrogate has no UTF-8 form, so it gets "u:" plus the hex of its UTF-16 code
// units instead. A key that is still
// over the server's 128 characters fails ALERT_KEY_PATTERN, and the alert is
// shown without an ack button and with a note saying why.
export function alertKey(prefix: string, id: string | number): string {
  const text = String(id)
  if (SAFE_KEY_ID.test(text)) return `${prefix}-${text}`
  if (LONE_SURROGATE.test(text)) {
    const units = Array.from({ length: text.length }, (_, index) => text.charCodeAt(index).toString(16).padStart(4, '0')).join('')
    return `${prefix}-u:${units}`
  }
  const hex = Array.from(encoder.encode(text), (byte) => byte.toString(16).padStart(2, '0')).join('')
  return `${prefix}-x:${hex}`
}

/** Stored acks keyed by alert key, valued by fingerprint. */
export type AlertAcks = ReadonlyMap<string, string>

export type TokenStage = 'warn' | 'danger'

const encoder = new TextEncoder()

/** fnv1a returns the 32-bit FNV-1a hash of the UTF-8 bytes as 8 hex digits. */
export function fnv1a(text: string): string {
  let hash = 0x811c9dc5
  for (const byte of encoder.encode(text)) {
    hash ^= byte
    hash = Math.imul(hash, 0x01000193)
  }
  return (hash >>> 0).toString(16).padStart(8, '0')
}

export function tokenStage(days: number): TokenStage {
  return days <= 0 ? 'danger' : 'warn'
}

// Project fingerprints include created_at: a deleted and re-registered
// project reuses its GitLab id, and the old ack must not hide the new alert.
export function tokenFingerprint(project: { created_at?: string; token_expires_at?: string }, stage: TokenStage): string {
  return `${project.created_at || ''}|${project.token_expires_at || ''}|${stage}`
}

// A failed operation keeps both last_refresh_at and base_sha. last_refresh_at
// only advances on onboarding or a successful context generation; a plain
// successful base refresh moves base_sha instead. Together they change across
// most recoveries. Known gap: a recovery that moves neither (for example a
// refresh that finds the same base and skips context generation) followed by
// the same classified error keeps the alert read.
export function workspaceFingerprint(project: { created_at?: string; workspace?: { last_error?: string; last_refresh_at?: string; base_sha?: string } }): string {
  const workspace = project.workspace
  return `${project.created_at || ''}|${fnv1a(workspace?.last_error || '')}|${workspace?.last_refresh_at || ''}|${workspace?.base_sha || ''}`
}

export function disabledFingerprint(project: { created_at?: string; revision?: number; updated_at?: string }): string {
  const version = typeof project.revision === 'number' ? `r${project.revision}` : `u${project.updated_at || ''}`
  return `${project.created_at || ''}|${version}`
}

/** A failed run never changes; a rerun creates a new workflow id. */
export const REVIEW_FAILURE_FINGERPRINT = 'failed'

export function publicationFingerprint(error?: string): string {
  return `failed|${fnv1a(error || '')}`
}

export function retryFingerprint(reason?: string): string {
  return fnv1a(reason || '')
}

function utcDate(now: number): string {
  return new Date(now).toISOString().slice(0, 10)
}

// Provider stats are a rolling 24h count without a last-error time, so the
// ack is approximate: it holds for the same UTC day while the count does not
// rise.
export function providerFingerprint(errors: number, now: number): string {
  return `${utcDate(now)}|${errors}`
}

export function providerAcked(stored: string | undefined, errors: number, now: number): boolean {
  if (!stored) return false
  const [date, count] = stored.split('|')
  const ackedErrors = Number(count)
  if (date !== utcDate(now) || count === undefined || !Number.isFinite(ackedErrors)) return false
  return errors <= ackedErrors
}

export function isAcked(acks: AlertAcks, key: string, fingerprint: string): boolean {
  return acks.get(key) === fingerprint
}

interface TimedHit {
  created_at?: string
  finished_at?: string
}

/** finishedMs is null when a hit carries no parseable time at all. */
function finishedMs(hit: TimedHit): number | null {
  const finished = hit.finished_at ? Date.parse(hit.finished_at) : NaN
  if (Number.isFinite(finished)) return finished
  const created = hit.created_at ? Date.parse(hit.created_at) : NaN
  return Number.isFinite(created) ? created : null
}

/** False when no hit carries a parseable time, so no watermark can be placed. */
export function hasTimedHit(hits: readonly TimedHit[]): boolean {
  return hits.some((hit) => finishedMs(hit) !== null)
}

// watermarkFingerprint stores max(finished_at) of the hit set the user saw.
// created_at would lose a review created earlier that finishes later, and the
// ack time would swallow hits that finished after loading but before the
// click. The watermark never moves backwards. A hit with no parseable time
// cannot be placed on the timeline: it does not move the watermark and always
// counts as new (see countSinceWatermark), so it can never be read as epoch.
export function watermarkFingerprint(hits: readonly TimedHit[], previous?: string): string {
  let max = 0
  for (const hit of hits) max = Math.max(max, finishedMs(hit) ?? 0)
  const prior = previous ? Date.parse(previous) : NaN
  if (Number.isFinite(prior)) max = Math.max(max, prior)
  return new Date(max).toISOString()
}

/**
 * Hits that finished after the stored watermark. An unreadable watermark
 * counts every hit, and a hit with no parseable time always counts as new.
 */
export function countSinceWatermark(hits: readonly TimedHit[], stored: string): number {
  const watermark = Date.parse(stored)
  if (!Number.isFinite(watermark)) return hits.length
  return hits.filter((hit) => {
    const finished = finishedMs(hit)
    return finished === null || finished > watermark
  }).length
}

export interface AggregateAckState {
  acked: boolean
  count: number
  /** The count may be larger than shown because more pages exist. */
  plus: boolean
  /** The count only includes hits since the last ack. */
  sinceAck: boolean
}

export function aggregateAckState(hits: readonly TimedHit[], hasMore: boolean, stored: string | undefined): AggregateAckState {
  if (stored === undefined) return { acked: false, count: hits.length, plus: hasMore, sinceAck: false }
  const fresh = countSinceWatermark(hits, stored)
  if (fresh === 0) return { acked: true, count: hits.length, plus: hasMore, sinceAck: false }
  // Accepted approximation: pages are ordered by created_at, not finished_at,
  // so an unloaded older-created review may have finished after the
  // watermark. "+" is kept only when every loaded hit is new; otherwise the
  // count covers the loaded hits only.
  return { acked: false, count: fresh, plus: hasMore && fresh === hits.length, sinceAck: true }
}
