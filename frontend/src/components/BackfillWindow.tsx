import { useCallback, useEffect, useMemo, useState } from "react"
import { EventsOn } from "../lib/wailsRuntime"
import {
  CloseBackfillWindow,
  GetBackfillProgress,
} from "../../bindings/github.com/lugvitc/amazingwhats/api/api.js"

// Every value rendered here comes from a real backend event or binding. The UI
// never increments a counter or invents a chat: it only mirrors what the
// backend observed (joined groups + wa:history_backfill events).

type ChatStatus = "queued" | "active" | "done" | "skipped" | "failed"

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
  done: boolean
  requestsDone: boolean
  chats: BackfillChat[]
}

type HistoryEvent = {
  chatJID?: string
  sessionID?: string
  phase?: string
  stored?: number
  exhausted?: boolean
  failed?: boolean
  done?: boolean
}

const VALID_STATUS: ChatStatus[] = ["queued", "active", "done", "skipped", "failed"]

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
  const skipped = safeNumber(d.skipped) ?? 0
  const failed = safeNumber(d.failed) ?? 0
  const rawChats = Array.isArray(d.chats) ? d.chats : null
  return {
    phase: typeof d.phase === "string" ? d.phase : "",
    groups,
    started,
    skipped,
    failed,
    done: d.done === true,
    requestsDone: d.requestsDone === true,
    chats: rawChats ? rawChats.map(parseChat).filter((c): c is BackfillChat => c !== null) : [],
  }
}

const STATUS_STYLE: Record<ChatStatus, { label: string; className: string }> = {
  queued: {
    label: "Queued",
    className: "bg-black/[0.05] text-light-muted dark:bg-white/[0.08] dark:text-dark-muted",
  },
  active: {
    label: "Active",
    className: "bg-sky-500/15 text-sky-700 dark:bg-sky-400/15 dark:text-sky-300",
  },
  done: {
    label: "Done",
    className: "bg-emerald-500/15 text-emerald-700 dark:bg-emerald-400/15 dark:text-emerald-300",
  },
  skipped: {
    label: "Skipped",
    className: "bg-amber-500/15 text-amber-700 dark:bg-amber-400/15 dark:text-amber-300",
  },
  failed: {
    label: "Failed",
    className: "bg-red-500/15 text-red-700 dark:bg-red-400/15 dark:text-red-300",
  },
}

export function BackfillWindow() {
  const [snapshot, setSnapshot] = useState<BackfillSnapshot>({
    phase: "idle",
    groups: 0,
    started: 0,
    skipped: 0,
    failed: 0,
    done: false,
    requestsDone: false,
    chats: [],
  })
  const [notice, setNotice] = useState<string | null>(null)

  const applySnapshot = useCallback((value: unknown) => {
    const next = parseSnapshot(value)
    if (!next) return
    setSnapshot(prev => ({
      ...next,
      chats: next.chats.length > 0 || next.groups === 0 ? next.chats : prev.chats,
    }))
  }, [])

  // Re-read the authoritative snapshot from the backend. This also covers a
  // window opened after the early "started" event was emitted.
  const refresh = useCallback(async () => {
    try {
      const value = await GetBackfillProgress()
      applySnapshot(value)
      setNotice(null)
    } catch {
      setNotice("Could not refresh progress from the app. Please try again.")
    }
  }, [applySnapshot])

  useEffect(() => {
    const offProgress = EventsOn("wa:backfill_all_progress", (data: unknown) => {
      applySnapshot(data)
    })

    // Per-chat events keep the stored count and status live between the
    // coarser backfill_all_progress emissions. Correlation is by sessionID,
    // with chatJID as the honest fallback.
    const offHistory = EventsOn("wa:history_backfill", (data: unknown) => {
      if (!data || typeof data !== "object") return
      const e = data as HistoryEvent
      const sid = typeof e.sessionID === "string" && e.sessionID ? e.sessionID : null
      const jid = typeof e.chatJID === "string" && e.chatJID ? e.chatJID : null
      if (!sid && !jid) return
      const stored = safeNumber(e.stored)
      const isDone = e.done === true || e.phase === "done"

      setSnapshot(prev => {
        let matched = false
        const chats = prev.chats.map(chat => {
          if (!((sid && chat.sessionID === sid) || (!sid && jid && chat.jid === jid))) {
            return chat
          }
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
            sessionID: sid ?? chat.sessionID,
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

  const totals = useMemo(() => {
    let stored = 0
    let stalled = 0
    for (const c of snapshot.chats) {
      stored += c.stored
      if (c.stalled) stalled++
    }
    return { stored, stalled }
  }, [snapshot.chats])

  const close = useCallback(() => {
    void CloseBackfillWindow().catch(() => {
      setNotice("Could not close the window from the app. You can close it normally.")
    })
  }, [])

  const phaseLabel = snapshot.done
    ? snapshot.requestsDone
      ? "Requests finished"
      : "Complete"
    : snapshot.phase === "started" || snapshot.phase === "progress"
      ? "Backfilling"
      : snapshot.phase === "idle"
        ? "Idle"
        : snapshot.phase

  return (
    <main className="flex h-full min-h-0 flex-col bg-white text-light-text dark:bg-neutral-900 dark:text-dark-text">
      <header className="shrink-0 border-b border-black/[0.06] px-5 py-4 dark:border-white/[0.08]">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-lg font-semibold tracking-tight">Group history backfill</h1>
            <p className="mt-0.5 text-[13px] text-light-muted dark:text-dark-muted">
              Live progress for every chat the app asked your phone to backfill.
            </p>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={() => void refresh()}
              aria-label="Refresh backfill progress"
              className="rounded-lg bg-black/[0.05] px-3 py-1.5 text-[13px] font-medium text-light-text hover:bg-black/[0.09] dark:bg-white/[0.08] dark:text-dark-text dark:hover:bg-white/[0.13]"
            >
              Refresh
            </button>
            <button
              type="button"
              onClick={close}
              aria-label="Close backfill progress window"
              className="rounded-lg bg-black/[0.05] px-3 py-1.5 text-[13px] font-medium text-light-text hover:bg-black/[0.09] dark:bg-white/[0.08] dark:text-dark-text dark:hover:bg-white/[0.13]"
            >
              Close
            </button>
          </div>
        </div>

        <div className="mt-4 flex flex-wrap gap-2" aria-label="Backfill totals">
          <Stat label="Phase" value={phaseLabel} />
          <Stat label="Groups" value={String(snapshot.groups)} />
          <Stat label="Started" value={String(snapshot.started)} />
          <Stat label="Skipped" value={String(snapshot.skipped)} />
          <Stat label="Failed" value={String(snapshot.failed)} />
          <Stat label="Messages stored" value={String(totals.stored)} />
          <Stat label="Stalled" value={String(totals.stalled)} />
        </div>
      </header>

      {notice && (
        <div
          role="status"
          className="shrink-0 px-5 py-2 text-[13px] text-amber-700 dark:text-amber-300"
        >
          {notice}
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-auto px-5 py-4">
        {snapshot.chats.length === 0 ? (
          <p className="text-[14px] text-light-muted dark:text-dark-muted">
            No backfill has started yet. Use Settings → Advanced → Backfill all groups to begin.
          </p>
        ) : (
          <table
            className="w-full border-collapse text-left text-[13px]"
            aria-label="Per-chat backfill progress"
          >
            <thead className="sticky top-0 bg-white dark:bg-neutral-900">
              <tr className="border-b border-black/[0.08] dark:border-white/[0.1]">
                <th scope="col" className="py-2 pr-3 font-semibold">
                  Chat
                </th>
                <th scope="col" className="py-2 pr-3 font-semibold">
                  Type
                </th>
                <th scope="col" className="py-2 pr-3 font-semibold">
                  Status
                </th>
                <th scope="col" className="py-2 pr-3 text-right font-semibold">
                  Stored
                </th>
                <th scope="col" className="py-2 font-semibold">
                  Note
                </th>
              </tr>
            </thead>
            <tbody>
              {snapshot.chats.map(chat => {
                const badge = STATUS_STYLE[chat.status]
                return (
                  <tr
                    key={chat.jid}
                    className="border-b border-black/[0.04] align-top dark:border-white/[0.06]"
                  >
                    <td className="py-2 pr-3">
                      <div className="font-medium">{chat.name || chat.jid}</div>
                      <div className="mt-0.5 max-w-[22rem] truncate text-[12px] text-light-muted dark:text-dark-muted">
                        {chat.jid}
                      </div>
                    </td>
                    <td className="py-2 pr-3 capitalize text-light-muted dark:text-dark-muted">
                      {chat.type || "—"}
                    </td>
                    <td className="py-2 pr-3">
                      <span
                        aria-label={`Status: ${badge.label}`}
                        className={`inline-flex rounded-full px-2 py-0.5 text-[12px] font-medium ${badge.className}`}
                      >
                        {badge.label}
                      </span>
                    </td>
                    <td className="py-2 pr-3 text-right tabular-nums">{chat.stored}</td>
                    <td className="py-2">
                      {chat.stalled && (
                        <div
                          role="status"
                          aria-label={`${chat.name || chat.jid} has not reported new messages for a while`}
                          className="text-[12px] font-medium text-amber-700 dark:text-amber-300"
                        >
                          No new messages for a while — session is still active.
                        </div>
                      )}
                      {chat.sessionID && (
                        <div className="mt-0.5 max-w-[14rem] truncate text-[12px] text-light-muted dark:text-dark-muted">
                          session {chat.sessionID}
                        </div>
                      )}
                      {chat.error && (
                        <div className="mt-0.5 max-w-[22rem] text-[12px] text-red-700 dark:text-red-300">
                          {chat.error}
                        </div>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
    </main>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg bg-black/[0.04] px-3 py-2 dark:bg-white/[0.06]">
      <div className="text-[11px] uppercase tracking-wide text-light-muted dark:text-dark-muted">
        {label}
      </div>
      <div className="mt-0.5 text-[15px] font-semibold tabular-nums">{value}</div>
    </div>
  )
}
