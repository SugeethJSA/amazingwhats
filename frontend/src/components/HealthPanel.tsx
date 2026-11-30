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
  const width = 240
  const height = 48
  const firstAt = history[0]?.at ?? 0
  const latestAt = last?.at ?? firstAt
  const span = Math.max(latestAt - firstAt, 1)
  const yFor = (tone: ConnectionHistoryPoint["tone"]) =>
    tone === "online" ? 8 : tone === "connecting" ? 24 : 40
  // X really is elapsed time between recorded transitions, not a sample index.
  const xFor = (point: ConnectionHistoryPoint) =>
    history.length <= 1 ? 6 : 6 + ((point.at - firstAt) / span) * (width - 12)
  const points = history.map(point => `${xFor(point)},${yFor(point.tone)}`).join(" ")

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
      className="rounded-xl border border-light-border bg-light-secondary p-3 dark:border-dark-border dark:bg-dark-tertiary"
    >
      <div className="mb-2 flex items-center justify-between gap-2">
        <h3 className="text-[11px] font-semibold uppercase tracking-wide text-light-muted dark:text-dark-muted">
          Connection history
        </h3>
        <span className="text-[11px] font-medium text-light-muted dark:text-dark-muted">
          last {history.length} state change{history.length === 1 ? "" : "s"}
        </span>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className="h-12 w-full"
        role="img"
        aria-label={summary}
        preserveAspectRatio="none"
      >
        {/* Three honest state lanes: connected / connecting / disconnected. */}
        {[8, 24, 40].map(y => (
          <line
            key={y}
            x1={0}
            x2={width}
            y1={y}
            y2={y}
            stroke="currentColor"
            className="text-light-muted/30 dark:text-dark-muted/30"
            strokeWidth={1}
          />
        ))}
        {history.length > 1 && (
          <polyline
            points={points}
            fill="none"
            stroke={
              connection.tone === "offline"
                ? "var(--color-danger)"
                : connection.tone === "connecting"
                  ? "var(--color-warning)"
                  : "var(--color-green)"
            }
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
          />
        )}
        {last && (
          <circle
            cx={xFor(last)}
            cy={yFor(last.tone)}
            r={3}
            fill={
              connection.tone === "offline"
                ? "var(--color-danger)"
                : connection.tone === "connecting"
                  ? "var(--color-warning)"
                  : "var(--color-green)"
            }
          />
        )}
      </svg>
      <p className="mt-2 text-xs text-light-text dark:text-dark-text">
        Current: <span className="font-semibold">{connection.label}</span> — {connection.detail}
      </p>
      <p className="mt-1 text-[11px] text-light-muted dark:text-dark-muted">
        Latency unavailable (no existing measurement).
      </p>
      <p className="mt-1 text-[11px] text-light-muted dark:text-dark-muted">
        {secondsSinceChange === null
          ? "No connection changes recorded yet."
          : `Time since last state change: ${secondsSinceChange}s (not server latency).`}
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
      className={`rounded-xl border p-3 ${
        selected
          ? "border-[var(--color-green)] bg-green-muted"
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
          <span
            className={`mr-1.5 text-sm font-bold ${TONE_CLASS[notification.tone]}`}
            aria-hidden="true"
          >
            {TONE_GLYPH[notification.tone]}
          </span>
          <span className="text-[13px] font-medium text-light-text dark:text-dark-text">
            {notification.message}
          </span>
          <span className="mt-1 block text-[11px] text-light-muted dark:text-dark-muted">
            {TONE_LABEL[notification.tone]} · {formatTime(notification.createdAt)}
          </span>
        </button>
        <button
          type="button"
          className="shrink-0 rounded-full px-2 py-1 text-[11px] text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
          title="Dismiss"
          aria-label={`Dismiss alert: ${notification.message}`}
          onClick={() => removeNotification(notification.id)}
        >
          ✕
        </button>
      </div>
      {notification.action && (
        <button
          type="button"
          className="mt-2 rounded-lg border border-current px-2.5 py-1 text-[11px] font-semibold text-light-text hover:bg-black/5 dark:text-dark-text dark:hover:bg-white/10"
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

/**
 * Health is a first-class chat-list-pane destination (like Status and
 * Communities), not an overlay beside the rail. It carries its own header,
 * close control and scrollable list of real status alerts. Clicking a row
 * selects it for the detail surface in ChatScreen's right-hand pane.
 */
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
    // Focus the labelled pane on entry so screen readers announce it.
    panelRef.current?.focus()
  }, [])

  // Dismissing the health pane returns to Chats and restores focus to the
  // Health rail item that opened it.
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
      <div className="flex items-center justify-between gap-2 border-b border-light-border px-4 py-3 dark:border-dark-border">
        <div>
          <h2 className="text-sm font-semibold text-light-text dark:text-dark-text">Health</h2>
          <p className="text-[11px] text-light-muted dark:text-dark-muted">
            Connection and status alerts
          </p>
        </div>
        <button
          type="button"
          className="rounded-full p-2 text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
          aria-label="Close health panel"
          title="Close"
          onClick={closeHealth}
        >
          ✕
        </button>
      </div>

      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
        <ConnectionHistoryWidget history={connectionHistory} status={connectionStatus} />

        <section aria-label="Status alerts">
          <h3 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-light-muted dark:text-dark-muted">
            Status alerts {statusAlerts.length > 0 ? `(${statusAlerts.length})` : ""}
          </h3>
          {statusAlerts.length === 0 ? (
            <p className="rounded-xl border border-light-border bg-light-bg p-3 text-[13px] text-light-muted dark:border-dark-border dark:bg-dark-secondary dark:text-dark-muted">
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

        {/* D-LOGFEATTABLE-001: the app's own debug log is opened in the right
            detail pane, never embedded in this list. This entry is a real
            button with an honest hint about where the log comes from. */}
        <section aria-label="App log">
          <h3 className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-light-muted dark:text-dark-muted">
            Diagnostics
          </h3>
          <button
            type="button"
            id={APP_LOG_ENTRY_ID}
            aria-label="View app log — read-only, opens in the details pane"
            onClick={() => setHealthDetailMode("logs")}
            className="flex w-full items-center gap-3 rounded-xl border border-light-border bg-light-bg p-3 text-left transition-colors hover:bg-black/5 dark:border-dark-border dark:bg-dark-secondary dark:hover:bg-white/10"
          >
            <span
              className="text-base font-bold text-light-muted dark:text-dark-muted"
              aria-hidden="true"
            >
              ☰
            </span>
            <span className="min-w-0 flex-1">
              <span className="block text-[13px] font-medium text-light-text dark:text-dark-text">
                App log
              </span>
              <span className="mt-1 block text-[11px] text-light-muted dark:text-dark-muted">
                Read-only · opens in the details pane
              </span>
            </span>
            <span
              className="shrink-0 text-[11px] text-light-muted dark:text-dark-muted"
              aria-hidden="true"
            >
              →
            </span>
          </button>
        </section>
      </div>
    </aside>
  )
}
