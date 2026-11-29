import { useCallback, useEffect, useMemo, useState } from "react"
import { EventsOn } from "../lib/wailsRuntime"
import {
  CloseBackfillWindow,
  GetBackfillProgress,
} from "../../bindings/github.com/lugvitc/amazingwhats/api/api.js"

// Every value rendered here comes from a real backend event or binding. The UI
// never increments a counter or invents a chat: it only mirrors what the
// backend observed (joined groups + wa:history_backfill events).

type ChatStatus = "queued" | "active" | "waiting" | "done" | "failed" | "timed out"

type BackfillChat = {
  jid: string
  name: string
  type: string
  status: ChatStatus
  stored: number
  sessionID?: string
  error?: string
  stalled: boolean
}

type BackfillSnapshot = {
  phase: string
  groups: number
  started: number
  skipped: number
  failed: number
  timedOut: number
  done: boolean
  requestsDone: boolean
  chats: BackfillChat[]
}

type HistoryEvent = {
  sessionID?: string
  phase?: string
  stored?: number
  failed?: boolean
  done?: boolean
}

type FilterKey = "all" | "backfilling" | "stalled" | "waiting" | "failed" | "done"

const VALID_STATUS: ChatStatus[] = ["queued", "active", "waiting", "done", "failed", "timed out"]

const FILTERS: { key: FilterKey; label: string }[] = [
  { key: "all", label: "All" },
  { key: "backfilling", label: "Backfilling" },
  { key: "stalled", label: "Stalled" },
  { key: "waiting", label: "Waiting" },
  { key: "failed", label: "Failed" },
  { key: "done", label: "Done" },
]

function safeNumber(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null
}

function parseChat(value: unknown): BackfillChat | null {
  if (!value || typeof value !== "object") return null
  const c = value as Partial<BackfillChat>
  if (typeof c.jid !== "string" || c.jid === "") return null
  const stored = safeNumber(c.stored)
  return {
    jid: c.jid,
    name: typeof c.name === "string" ? c.name : "",
    type: typeof c.type === "string" ? c.type : "",
    status: VALID_STATUS.includes(c.status as ChatStatus) ? (c.status as ChatStatus) : "queued",
    stored: stored ?? 0,
    sessionID: typeof c.sessionID === "string" && c.sessionID ? c.sessionID : undefined,
    error: typeof c.error === "string" && c.error ? c.error : undefined,
    stalled: c.stalled === true,
  }
}

// Accept both the typed binding result and the event payload (plain object).
function parseSnapshot(value: unknown): BackfillSnapshot | null {
  if (!value || typeof value !== "object") return null
  const d = value as Record<string, unknown>
  const groups = safeNumber(d.groups)
  const started = safeNumber(d.started)
  if (groups === null || started === null) return null
  const rawChats = Array.isArray(d.chats) ? d.chats : null
  return {
    phase: typeof d.phase === "string" ? d.phase : "",
    groups,
    started,
    skipped: safeNumber(d.skipped) ?? 0,
    failed: safeNumber(d.failed) ?? 0,
    timedOut: safeNumber(d.timedOut) ?? 0,
    done: d.done === true,
    requestsDone: d.requestsDone === true,
    chats: rawChats ? rawChats.map(parseChat).filter((c): c is BackfillChat => c !== null) : [],
  }
}

// A chat that is waiting for a request slot reads "Waiting in queue" — it was
// NOT skipped. The only backend source for "skipped" is a genuinely ineligible
// chat, which never reaches this window.
function statusLabel(chat: BackfillChat): string {
  if (chat.stalled) return "Stalled"
  switch (chat.status) {
    case "active":
      return "Backfilling"
    case "waiting":
    case "queued":
    case "timed out":
      return chat.status === "timed out" ? "Timed out" : "Waiting in queue"
    case "failed":
      return "Failed"
    case "done":
      return "Done"
  }
}

// Pill tones are committed semantic tokens: green live, amber transient,
// red terminal failure, neutral settled. No local focus ring — the global
// :focus-visible baseline is the only focus cue.
function statusPillClass(chat: BackfillChat): string {
  if (
    chat.stalled ||
    chat.status === "waiting" ||
    chat.status === "queued" ||
    chat.status === "timed out"
  ) {
    return "bg-warning/15 text-action-ink dark:text-dark-text"
  }
  switch (chat.status) {
    case "active":
      return "bg-green-muted text-green-ink"
    case "failed":
      return "bg-danger-tint text-danger-ink"
    case "done":
      return "bg-black/[0.05] text-light-muted dark:bg-white/[0.08] dark:text-dark-muted"
  }
}

function matchesFilter(chat: BackfillChat, filter: FilterKey): boolean {
  switch (filter) {
    case "all":
      return true
    case "backfilling":
      return chat.status === "active" && !chat.stalled
    case "stalled":
      return chat.stalled
    case "waiting":
      // "Timed out" is terminal, not waiting — never inflate this count.
      return chat.status === "queued" || chat.status === "waiting"
    case "failed":
      return chat.status === "failed"
    case "done":
      return chat.status === "done"
  }
}

function RefreshIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      className="h-4 w-4 shrink-0"
    >
      <path d="M20 11a8 8 0 1 0-2.3 5.7" strokeLinecap="round" />
      <path d="M20 5v6h-6" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function CloseIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      className="h-4 w-4 shrink-0"
    >
      <path d="M6 6l12 12M18 6L6 18" strokeLinecap="round" />
    </svg>
  )
}

function ChevronIcon({ expanded }: { expanded: boolean }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      className={`h-4 w-4 shrink-0 transition-transform duration-200 motion-reduce:transition-none ${expanded ? "rotate-90" : ""}`}
    >
      <path d="M9 6l6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

export function BackfillWindow() {
  const [snapshot, setSnapshot] = useState<BackfillSnapshot>({
    phase: "idle",
    groups: 0,
    started: 0,
    skipped: 0,
    failed: 0,
    timedOut: 0,
    done: false,
    requestsDone: false,
    chats: [],
  })
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [filter, setFilter] = useState<FilterKey>("all")
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})

  const applySnapshot = useCallback((value: unknown) => {
    const next = parseSnapshot(value)
    if (!next) return
    setLoading(false)
    setSnapshot(prev => ({
      ...next,
      chats: next.chats.length > 0 || next.groups === 0 ? next.chats : prev.chats,
    }))
  }, [])

  // Re-read the authoritative snapshot from the backend. This also covers a
  // window opened after the early "started" event was emitted.
  const refresh = useCallback(async () => {
    setRefreshing(true)
    try {
      const value = await GetBackfillProgress()
      applySnapshot(value)
      setError(null)
    } catch {
      // Never render a raw binding error: it can contain chat JIDs.
      setError(
        "Could not load backfill progress from the app. Make sure the app is still running, then press Refresh.",
      )
    } finally {
      setRefreshing(false)
      setLoading(false)
    }
  }, [applySnapshot])

  useEffect(() => {
    const offProgress = EventsOn("wa:backfill_all_progress", (data: unknown) => {
      applySnapshot(data)
    })

    // Per-chat events keep the stored count and status live between the
    // coarser backfill_all_progress emissions. Correlation is by sessionID,
    // exactly like the backend's listener: a JID-only event is never allowed
    // to flip a waiting or timed-out row into "active".
    const offHistory = EventsOn("wa:history_backfill", (data: unknown) => {
      if (!data || typeof data !== "object") return
      const e = data as HistoryEvent
      const sid = typeof e.sessionID === "string" && e.sessionID ? e.sessionID : null
      if (!sid) return
      const stored = safeNumber(e.stored)
      const isDone = e.done === true || e.phase === "done"

      setSnapshot(prev => {
        let matched = false
        const chats = prev.chats.map(chat => {
          if (chat.sessionID !== sid) return chat
          matched = true
          const nextStored = stored !== null ? Math.max(chat.stored, stored) : chat.stored
          return {
            ...chat,
            stored: nextStored,
            status: isDone
              ? e.failed
                ? ("failed" as ChatStatus)
                : ("done" as ChatStatus)
              : ("active" as ChatStatus),
            stalled: false,
            error: undefined,
          }
        })
        return matched ? { ...prev, chats } : prev
      })
    })

    void refresh()
    return () => {
      offProgress()
      offHistory()
    }
  }, [applySnapshot, refresh])

  const counts = useMemo(() => {
    const c = {
      all: snapshot.chats.length,
      backfilling: 0,
      stalled: 0,
      waiting: 0,
      failed: 0,
      done: 0,
      stored: 0,
    }
    for (const chat of snapshot.chats) {
      c.stored += chat.stored
      if (chat.stalled) c.stalled++
      if (matchesFilter(chat, "backfilling")) c.backfilling++
      if (matchesFilter(chat, "waiting")) c.waiting++
      if (matchesFilter(chat, "failed")) c.failed++
      if (matchesFilter(chat, "done")) c.done++
    }
    return c
  }, [snapshot.chats])

  const rows = useMemo(
    () => snapshot.chats.filter(chat => matchesFilter(chat, filter)),
    [snapshot.chats, filter],
  )

  const close = useCallback(() => {
    void CloseBackfillWindow().catch(() => {
      setError("Could not close the window from the app. You can close it normally.")
    })
  }, [])

  const toggleRow = useCallback((jid: string) => {
    setExpanded(prev => ({ ...prev, [jid]: !prev[jid] }))
  }, [])

  return (
    <main className="flex h-full min-h-0 flex-col bg-light-bg text-light-text dark:bg-dark-bg dark:text-dark-text">
      <header className="shrink-0 border-b border-black/[0.06] px-5 py-4 dark:border-white/[0.08]">
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h1 className="text-[18px] font-semibold tracking-tight">Backfilling messages</h1>
            <p className="mt-0.5 text-[13px] text-light-muted dark:text-dark-muted">
              Live progress from your phone
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={() => void refresh()}
              disabled={refreshing}
              className="inline-flex min-h-11 items-center gap-2 rounded-xl bg-black/[0.05] px-4 py-2 text-[13px] font-medium text-light-text transition-colors duration-200 hover:bg-black/[0.09] disabled:cursor-not-allowed disabled:opacity-40 dark:bg-white/[0.08] dark:text-dark-text dark:hover:bg-white/[0.13]"
            >
              <RefreshIcon />
              Refresh
            </button>
            <button
              type="button"
              onClick={close}
              className="inline-flex min-h-11 items-center gap-2 rounded-xl bg-black/[0.05] px-4 py-2 text-[13px] font-medium text-light-text transition-colors duration-200 hover:bg-black/[0.09] disabled:cursor-not-allowed disabled:opacity-40 dark:bg-white/[0.08] dark:text-dark-text dark:hover:bg-white/[0.13]"
            >
              <CloseIcon />
              Close
            </button>
          </div>
        </div>

        {/* One compact, honest status line — never a grid of hero cards. */}
        <p className="mt-3 text-[12px] tabular-nums text-light-muted dark:text-dark-muted">
          {snapshot.groups} groups · {counts.backfilling} backfilling · {counts.waiting} waiting ·{" "}
          {counts.failed} failed · {counts.stored} messages stored · {counts.stalled} stalled
        </p>
      </header>

      <div
        className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-black/[0.06] px-5 py-2.5 dark:border-white/[0.08]"
        role="group"
        aria-label="Filter chats by status"
      >
        {FILTERS.map(f => {
          const active = filter === f.key
          return (
            <button
              key={f.key}
              type="button"
              aria-pressed={active}
              onClick={() => setFilter(f.key)}
              className={`inline-flex min-h-11 items-center gap-1.5 rounded-xl px-3 py-2 text-[12px] font-medium tabular-nums transition-colors duration-200 ${
                active
                  ? "bg-green-muted text-green-ink"
                  : "text-light-muted hover:bg-black/[0.05] hover:text-light-text dark:text-dark-muted dark:hover:bg-white/[0.08] dark:hover:text-dark-text"
              }`}
            >
              {f.label}
              <span className={active ? "opacity-80" : "opacity-70"}>{counts[f.key]}</span>
            </button>
          )
        })}
      </div>

      {error && (
        <div
          role="alert"
          className="shrink-0 border-b border-danger/20 bg-danger-tint px-5 py-2.5 text-[13px] text-danger-ink dark:text-danger-ink"
        >
          {error}
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-auto px-5 py-3">
        {loading ? (
          <SkeletonRows />
        ) : snapshot.chats.length === 0 ? (
          <div className="mx-auto mt-16 max-w-md text-center">
            <p className="text-[15px] font-semibold">No backfill has run yet</p>
            <p className="mt-1 text-[13px] leading-relaxed text-light-muted dark:text-dark-muted">
              Open Settings → Advanced → Backfill all groups to start one. Live rows appear here as
              your phone responds — nothing is counted until a request actually succeeds.
            </p>
          </div>
        ) : rows.length === 0 ? (
          <div className="mx-auto mt-16 max-w-md text-center">
            <p className="text-[15px] font-semibold">
              Nothing in “{FILTERS.find(f => f.key === filter)?.label}”
            </p>
            <p className="mt-1 text-[13px] text-light-muted dark:text-dark-muted">
              No chats are in this state right now. Choose All to see every row.
            </p>
          </div>
        ) : (
          <table
            className="w-full border-collapse text-left text-[13px]"
            aria-label="Per-chat backfill progress"
          >
            <thead className="sticky top-0 z-10 bg-light-bg dark:bg-dark-bg">
              <tr className="border-b border-black/[0.08] dark:border-white/[0.1]">
                <th
                  scope="col"
                  className="py-2 pr-3 font-medium text-light-muted dark:text-dark-muted"
                >
                  Chat
                </th>
                <th
                  scope="col"
                  className="py-2 pr-3 font-medium text-light-muted dark:text-dark-muted"
                >
                  Status
                </th>
                <th
                  scope="col"
                  className="py-2 pr-3 text-right font-medium text-light-muted dark:text-dark-muted"
                >
                  Messages
                </th>
                <th scope="col" className="py-2 font-medium text-light-muted dark:text-dark-muted">
                  Detail
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map(chat => {
                const isExpanded = expanded[chat.jid] === true
                const detailId = `backfill-detail-${chat.jid.replace(/[^a-zA-Z0-9_-]/g, "_")}`
                const isBackfilling = chat.status === "active" && !chat.stalled
                const summary = chat.error
                  ? chat.error
                  : chat.stalled
                    ? "No new messages for a while — session still active"
                    : chat.sessionID
                      ? `session ${chat.sessionID}`
                      : ""
                return (
                  <FragmentRow
                    key={chat.jid}
                    chat={chat}
                    isExpanded={isExpanded}
                    detailId={detailId}
                    isBackfilling={isBackfilling}
                    summary={summary}
                    onToggle={() => toggleRow(chat.jid)}
                  />
                )
              })}
            </tbody>
          </table>
        )}
      </div>
    </main>
  )
}

type FragmentRowProps = {
  chat: BackfillChat
  isExpanded: boolean
  detailId: string
  isBackfilling: boolean
  summary: string
  onToggle: () => void
}

function FragmentRow({
  chat,
  isExpanded,
  detailId,
  isBackfilling,
  summary,
  onToggle,
}: FragmentRowProps) {
  return (
    <>
      <tr className="border-b border-black/[0.04] align-middle dark:border-white/[0.06]">
        <td className="py-2 pr-3">
          <div className="flex min-w-0 items-baseline gap-2">
            <span className="max-w-[22rem] truncate font-medium">{chat.name || chat.jid}</span>
            <span className="max-w-[20rem] truncate text-[11px] text-light-muted dark:text-dark-muted">
              {chat.jid}
            </span>
          </div>
          {/* A 2px state line marks a genuinely in-flight row. It carries no
              numeric percentage: stored counts come only from real events. */}
          {isBackfilling && (
            <div aria-hidden="true" className="mt-1.5 h-0.5 w-full rounded-full bg-green" />
          )}
        </td>
        <td className="py-2 pr-3">
          <span
            aria-label={`Status: ${statusLabel(chat)}`}
            className={`inline-flex rounded-full px-2 py-0.5 text-[11px] font-medium ${statusPillClass(chat)}`}
          >
            {statusLabel(chat)}
          </span>
        </td>
        <td className="py-2 pr-3 text-right tabular-nums">{chat.stored}</td>
        <td className="py-2">
          <button
            type="button"
            aria-expanded={isExpanded}
            aria-controls={detailId}
            onClick={onToggle}
            className="inline-flex max-w-full items-center gap-1.5 rounded-lg text-left text-[12px] text-light-muted transition-colors duration-200 hover:text-light-text disabled:cursor-not-allowed disabled:opacity-40 dark:text-dark-muted dark:hover:text-dark-text"
          >
            <ChevronIcon expanded={isExpanded} />
            <span className="truncate">{summary || "Details"}</span>
          </button>
        </td>
      </tr>
      {isExpanded && (
        <tr className="border-b border-black/[0.04] dark:border-white/[0.06]">
          <td colSpan={4} id={detailId} className="bg-black/[0.02] px-3 py-2 dark:bg-white/[0.03]">
            {chat.error && (
              <p className="text-[12px] leading-relaxed text-danger-ink dark:text-danger-ink">
                {chat.error}
              </p>
            )}
            {chat.stalled && (
              <p className="text-[12px] leading-relaxed text-action-ink dark:text-dark-text">
                This chat has not reported new messages for a while. The session is still active; it
                is left untouched.
              </p>
            )}
            {chat.sessionID && (
              <p className="mt-1 text-[11px] tabular-nums text-light-muted dark:text-dark-muted">
                session {chat.sessionID}
              </p>
            )}
            {!chat.error && !chat.stalled && !chat.sessionID && (
              <p className="text-[12px] text-light-muted dark:text-dark-muted">
                No further detail has been reported for this chat yet.
              </p>
            )}
          </td>
        </tr>
      )}
    </>
  )
}

function SkeletonRows() {
  return (
    <table
      className="w-full border-collapse text-left text-[13px]"
      aria-label="Loading backfill progress"
      aria-busy="true"
    >
      <tbody>
        {Array.from({ length: 6 }, (_, i) => (
          <tr key={i} className="border-b border-black/[0.04] dark:border-white/[0.06]">
            <td className="py-3 pr-3">
              <div className="skeleton h-3 w-40 rounded" />
            </td>
            <td className="py-3 pr-3">
              <div className="skeleton h-3 w-20 rounded-full" />
            </td>
            <td className="py-3 pr-3">
              <div className="skeleton ml-auto h-3 w-8 rounded" />
            </td>
            <td className="py-3">
              <div className="skeleton h-3 w-32 rounded" />
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}
