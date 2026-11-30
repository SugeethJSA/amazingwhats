import { useEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react"
import { useUIStore, type ConnectionHistoryPoint, type Notification } from "../store/useUIStore"
import { connectionView, type ConnectionView } from "../lib/connection"

/**
 * Shared connection cue. `unstable` is a real keepalive-timeout state from the
 * backend (wa:connection_unstable), not a disconnection: it is amber and says
 * exactly what happened. Everything else uses the original mapping unchanged.
 */
export function connectionCue(status: string): ConnectionView {
  if (status === "unstable") {
    return {
      label: "Connection unstable",
      detail: "Keepalive checks are timing out; the link is not confirmed down",
      tone: "connecting",
    }
  }
  return connectionView(status)
}

/** Shared with NavRail so focus can be returned to the exact toggle button. */
export const HEALTH_TOGGLE_ID = "health-panel-toggle"

/** Stable id for a selectable alert row, used to restore focus after Back. */
export const healthAlertRowId = (id: number) => `health-alert-row-${id}`

/** Stable id for the App log entry, used to restore focus after closing the log view. */
export const APP_LOG_ENTRY_ID = "health-app-log-entry"

/**
 * Move focus back to the alert row whose detail was being viewed. On narrow
 * layouts the list pane remounts when the detail closes, so retry after paint.
 * If the alert was dismissed meanwhile, fall back to the labelled Health pane.
 */
export function restoreHealthAlertFocus(id: number) {
  const focus = () => {
    const row = document.getElementById(healthAlertRowId(id))
    if (row) {
      row.focus()
      return
    }
    document.getElementById("health-alerts-pane")?.focus()
  }
  focus()
  requestAnimationFrame(() => requestAnimationFrame(focus))
}

/**
 * Return focus to the App log entry after the log view closes. As with alert
 * rows, the list pane remounts on narrow layouts, so retry after paint; fall
 * back to the labelled Health pane if the entry is not present.
 */
export function restoreAppLogEntryFocus() {
  const focus = () => {
    const entry = document.getElementById(APP_LOG_ENTRY_ID)
    if (entry) {
      entry.focus()
      return
    }
    document.getElementById("health-alerts-pane")?.focus()
  }
  focus()
  requestAnimationFrame(() => requestAnimationFrame(focus))
}

export const TONE_LABEL: Record<Notification["tone"], string> = {
  info: "Info",
  success: "Success",
  warning: "Warning",
  error: "Error",
}

export const TONE_GLYPH: Record<Notification["tone"], string> = {
  info: "ℹ",
  success: "✓",
  warning: "⚠",
  error: "✕",
}

export const TONE_CLASS: Record<Notification["tone"], string> = {
  info: "text-[var(--color-link-ink)]",
  success: "text-[var(--color-green-ink)]",
  warning: "text-[var(--color-warning)]",
  error: "text-[var(--color-danger)]",
}

export function formatTime(at: number): string {
  return new Date(at).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  })
}

const TONE_COLOR: Record<Notification["tone"], string> = {
  info: "var(--color-link-ink)",
  success: "var(--color-green-ink)",
  warning: "var(--color-warning)",
  error: "var(--color-danger)",
}

const CONN_TONE_COLOR: Record<"online" | "connecting" | "offline", string> = {
  online: "var(--color-green)",
  connecting: "var(--color-warning)",
  offline: "var(--color-danger)",
}

/**
 * Connection-to-server widget. It plots ONLY real wa:status transitions already
 * recorded in the store (`connectionHistory`), captured from the wa:status events
 * the backend emits. It performs no pings, fetches or other network activity.
 *
 * Investigation result: HyperMeow's keepalive.go sends its own IQ ping but only
 * exposes KeepAliveTimeout{ErrorCount, LastSuccess} / KeepAliveRestored{} — no
 * round-trip milliseconds — and api/api.go does not surface a latency sample.
 * So no millisecond latency is invented; the widget says so explicitly.
 */
function ConnectionHistoryWidget({
  history,
  status,
}: {
  history: ConnectionHistoryPoint[]
  status: string
}) {
  const connection = connectionCue(status)
  // Local tick only: recomputes "time since last change" from the already
  // recorded timestamp. No network call and no synthetic latency sample.
  const [, setTick] = useState(0)
  useEffect(() => {
    const timer = window.setInterval(() => setTick(value => value + 1), 1000)
    return () => window.clearInterval(timer)
  }, [])

  const last = history[history.length - 1]
  const secondsSinceChange = last ? Math.max(0, Math.floor((Date.now() - last.at) / 1000)) : null
  const width = 320
  const firstAt = history[0]?.at ?? 0
  const latestAt = last?.at ?? firstAt
  const span = Math.max(latestAt - firstAt, 1)

  const segments = history.map((point, index) => {
    const startX = history.length <= 1 ? 0 : ((point.at - firstAt) / span) * width
    const next = history[index + 1]
    const endX = next ? ((next.at - firstAt) / span) * width : width
    return {
      x: startX,
      width: Math.max(endX - startX, 2),
      tone: point.tone,
    }
  })

  const summary = `Connection history: ${history.length} recorded state change${
    history.length === 1 ? "" : "s"
  }. Current state: ${connection.label}. ${
    secondsSinceChange === null
      ? "No changes recorded yet."
      : `Last change ${secondsSinceChange} seconds ago.`
  } No server latency measurement is available.`

  return (
    <section
      aria-label="Connection to server"
      className="rounded-xl border border-light-border bg-light-secondary p-4 dark:border-dark-border dark:bg-dark-tertiary"
    >
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-[13px] font-semibold text-light-text dark:text-dark-text">
          Connection
        </h3>
        <span className="text-[11px] text-light-muted dark:text-dark-muted">
          {history.length} recorded change{history.length === 1 ? "" : "s"}
        </span>
      </div>

      <div className="mt-3 flex items-center gap-2">
        <span
          className="h-2.5 w-2.5 shrink-0 rounded-full"
          style={{ backgroundColor: CONN_TONE_COLOR[connection.tone] }}
          aria-hidden="true"
        />
        <span className="text-[15px] font-semibold text-light-text dark:text-dark-text">
          {connection.label}
        </span>
      </div>
      <p className="mt-1 text-[13px] text-light-muted dark:text-dark-muted">
        {connection.detail}
      </p>

      <dl className="mt-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-[12px]">
        <dt className="text-light-muted dark:text-dark-muted">Last change</dt>
        <dd className="text-light-text dark:text-dark-text">
          {last ? new Date(last.at).toLocaleString() : "—"}
        </dd>
        <dt className="text-light-muted dark:text-dark-muted">Time since change</dt>
        <dd className="text-light-text dark:text-dark-text">
          {secondsSinceChange === null ? "—" : `${secondsSinceChange}s`}
        </dd>
        <dt className="text-light-muted dark:text-dark-muted">Recorded transitions</dt>
        <dd className="text-light-text dark:text-dark-text">{history.length}</dd>
      </dl>

      <div className="mt-4">
        <p className="mb-1 text-[11px] font-medium text-light-muted dark:text-dark-muted">
          Status timeline
        </p>
        <svg
          viewBox={`0 0 ${width} 10`}
          className="h-2.5 w-full"
          role="img"
          aria-label={summary}
          preserveAspectRatio="none"
        >
          <rect
            x={0}
            y={0}
            width={width}
            height={10}
            rx={5}
            className="fill-light-tertiary dark:fill-dark-tertiary"
          />
          {segments.map((segment, index) => (
            <rect
              key={index}
              x={segment.x}
              y={0}
              width={segment.width}
              height={10}
              rx={5}
              fill={CONN_TONE_COLOR[segment.tone]}
            />
          ))}
        </svg>
        <div className="mt-1 flex items-center justify-between text-[11px] text-light-muted dark:text-dark-muted">
          <span>{firstAt ? new Date(firstAt).toLocaleTimeString() : "—"}</span>
          <span>{latestAt ? new Date(latestAt).toLocaleTimeString() : "—"}</span>
        </div>
      </div>

      <p className="mt-3 text-[12px] text-light-muted dark:text-dark-muted">
        Latency unavailable (no server measurement exists).
      </p>
      <p className="sr-only">{summary}</p>
    </section>
  )
}

function AlertRow({ notification }: { notification: Notification }) {
  const selectedAlertId = useUIStore(state => state.selectedAlertId)
  const setSelectedAlertId = useUIStore(state => state.setSelectedAlertId)
  const removeNotification = useUIStore(state => state.removeNotification)
  const selected = selectedAlertId === notification.id

  return (
    <li
      className={`rounded-lg border p-3 ${
        selected
          ? "border-[var(--color-green)] bg-[var(--color-green-muted)]"
          : "border-light-border bg-light-bg dark:border-dark-border dark:bg-dark-secondary"
      }`}
    >
      <div className="flex items-start gap-2">
        <button
          type="button"
          id={healthAlertRowId(notification.id)}
          className="min-w-0 flex-1 text-left"
          aria-current={selected ? "true" : undefined}
          onClick={() => setSelectedAlertId(notification.id)}
        >
          <span className="flex items-center gap-2">
            <span
              className={`h-2 w-2 shrink-0 rounded-full ${TONE_CLASS[notification.tone]}`}
              style={{ backgroundColor: "currentColor" }}
              aria-hidden="true"
            />
            <span className={`text-[12px] font-medium ${TONE_CLASS[notification.tone]}`}>
              {TONE_LABEL[notification.tone]}
            </span>
          </span>
          <span className="mt-1 block text-[13px] text-light-text dark:text-dark-text">
            {notification.message}
          </span>
          <span className="mt-1 block text-[11px] text-light-muted dark:text-dark-muted">
            {formatTime(notification.createdAt)}
          </span>
        </button>
        <button
          type="button"
          className="shrink-0 rounded-md p-1 text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
          title="Dismiss"
          aria-label={`Dismiss alert: ${notification.message}`}
          onClick={() => removeNotification(notification.id)}
        >
          <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
            <path
              d="M3 3l8 8M11 3l-8 8"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
            />
          </svg>
        </button>
      </div>
      {notification.action && (
        <button
          type="button"
          className="mt-2 rounded-md border border-light-border px-2.5 py-1.5 text-[12px] font-medium text-light-text hover:bg-black/5 dark:border-dark-border dark:text-dark-text dark:hover:bg-white/10"
          onClick={() => {
            notification.action?.onClick()
            removeNotification(notification.id)
          }}
        >
          {notification.action.label}
        </button>
      )}
    </li>
  )
}

export function HealthPanel() {
  const panelRef = useRef<HTMLElement | null>(null)
  const setHealthPanelOpen = useUIStore(state => state.setHealthPanelOpen)
  const setSidebarView = useUIStore(state => state.setSidebarView)
  const connectionStatus = useUIStore(state => state.connectionStatus)
  const connectionHistory = useUIStore(state => state.connectionHistory)
  const notifications = useUIStore(state => state.notifications)
  const setHealthDetailMode = useUIStore(state => state.setHealthDetailMode)
  const statusAlerts = notifications.filter(notification => notification.kind === "status")

  useEffect(() => {
    panelRef.current?.focus()
  }, [])

  const closeHealth = () => {
    setHealthPanelOpen(false)
    setSidebarView("chats")
    document.getElementById(HEALTH_TOGGLE_ID)?.focus()
  }

  const onKeyDown = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key === "Escape") {
      event.stopPropagation()
      closeHealth()
    }
  }

  return (
    <aside
      ref={panelRef}
      id="health-alerts-pane"
      role="complementary"
      aria-label="Health alerts"
      tabIndex={-1}
      onKeyDown={onKeyDown}
      className="flex h-full w-full flex-col bg-light-bg outline-none dark:bg-dark-bg"
      style={{ fontFamily: "Inter, system-ui, sans-serif" }}
    >
      <div className="flex items-center justify-between gap-3 border-b border-light-border px-4 py-3 dark:border-dark-border">
        <div className="min-w-0">
          <h2 className="text-[15px] font-semibold text-light-text dark:text-dark-text">
            Health
          </h2>
          <p className="text-[12px] text-light-muted dark:text-dark-muted">
            Connection and status alerts
          </p>
        </div>
        <button
          type="button"
          className="shrink-0 rounded-md p-1.5 text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
          aria-label="Close health panel"
          title="Close"
          onClick={closeHealth}
        >
          <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path
              d="M4 4l8 8M12 4l-8 8"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
            />
          </svg>
        </button>
      </div>

      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
        <ConnectionHistoryWidget history={connectionHistory} status={connectionStatus} />

        <section aria-label="Status alerts" className="flex flex-col gap-2">
          <h3 className="text-[12px] font-semibold text-light-muted dark:text-dark-muted">
            Status alerts{statusAlerts.length > 0 ? ` (${statusAlerts.length})` : ""}
          </h3>
          {statusAlerts.length === 0 ? (
            <p className="rounded-lg border border-light-border bg-light-bg p-3 text-[13px] text-light-muted dark:border-dark-border dark:bg-dark-secondary dark:text-dark-muted">
              No status alerts pending. Connection and background updates look normal.
            </p>
          ) : (
            <ul className="flex flex-col gap-2">
              {statusAlerts.map(notification => (
                <AlertRow key={notification.id} notification={notification} />
              ))}
            </ul>
          )}
        </section>

        <section aria-label="App log" className="flex flex-col gap-2">
          <h3 className="text-[12px] font-semibold text-light-muted dark:text-dark-muted">
            Diagnostics
          </h3>
          <button
            type="button"
            id={APP_LOG_ENTRY_ID}
            aria-label="View app log — read-only, opens in the details pane"
            onClick={() => setHealthDetailMode("logs")}
            className="flex w-full items-center gap-3 rounded-lg border border-light-border bg-light-bg px-3 py-2.5 text-left transition-colors hover:bg-black/5 dark:border-dark-border dark:bg-dark-secondary dark:hover:bg-white/10"
          >
            <span
              className="h-2 w-2 shrink-0 rounded-full bg-light-muted dark:bg-dark-muted"
              aria-hidden="true"
            />
            <span className="min-w-0 flex-1">
              <span className="block text-[13px] font-medium text-light-text dark:text-dark-text">
                App log
              </span>
              <span className="mt-0.5 block text-[11px] text-light-muted dark:text-dark-muted">
                Read-only · opens in the details pane
              </span>
            </span>
            <svg
              width="14"
              height="14"
              viewBox="0 0 14 14"
              fill="none"
              className="shrink-0 text-light-muted dark:text-dark-muted"
              aria-hidden="true"
            >
              <path
                d="M5 3l4 4-4 4"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </button>
        </section>
      </div>
    </aside>
  )
}