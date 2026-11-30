import { useEffect, useRef, type KeyboardEvent as ReactKeyboardEvent } from "react"
import {
  TONE_CLASS,
  TONE_LABEL,
  restoreHealthAlertFocus,
  restoreAppLogEntryFocus,
} from "./HealthPanel"
import { LogFeed } from "./LogFeed"
import { useUIStore } from "../store/useUIStore"

/**
 * Detail for the selected Health status alert, or — when the Health list's
 * App log entry was chosen — the app's read-only debug log. This renders inside
 * ChatScreen's right-hand detail pane — the same segment used for chat
 * history, Status and Communities — never as a floating overlay. Every alert
 * field shown comes from the real Notification in the store; an empty or stale
 * selection gets a neutral hint instead of sample content.
 */
export function AlertDetail() {
  const selectedAlertId = useUIStore(state => state.selectedAlertId)
  const setSelectedAlertId = useUIStore(state => state.setSelectedAlertId)
  const removeNotification = useUIStore(state => state.removeNotification)
  const notifications = useUIStore(state => state.notifications)
  const healthDetailMode = useUIStore(state => state.healthDetailMode)
  const setHealthDetailMode = useUIStore(state => state.setHealthDetailMode)
  const isLogs = healthDetailMode === "logs"
  const selectedAlert =
    notifications.find(n => n.id === selectedAlertId && n.kind === "status") ?? null
  const detailRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!isLogs && selectedAlertId !== null) detailRef.current?.focus()
  }, [isLogs, selectedAlertId])

  const backToAlerts = () => {
    const id = selectedAlertId
    setSelectedAlertId(null)
    if (id !== null) restoreHealthAlertFocus(id)
  }

  const backFromLogs = () => {
    if (selectedAlertId !== null) {
      setHealthDetailMode("alert")
      requestAnimationFrame(() => detailRef.current?.focus())
    } else {
      setHealthDetailMode(null)
      restoreAppLogEntryFocus()
    }
  }

  const dismissAlert = (id: number) => {
    removeNotification(id)
    restoreHealthAlertFocus(id)
  }

  const onKeyDown = (event: ReactKeyboardEvent<HTMLElement>) => {
    if (event.key === "Escape") {
      event.stopPropagation()
      if (isLogs) backFromLogs()
      else backToAlerts()
    }
  }

  return (
    <aside
      ref={detailRef}
      role="complementary"
      aria-label={isLogs ? "App log" : "Alert details"}
      tabIndex={-1}
      onKeyDown={onKeyDown}
      className="flex h-full w-full min-w-0 flex-col bg-light-bg outline-none dark:bg-dark-bg"
      style={{ fontFamily: "Inter, system-ui, sans-serif" }}
    >
      <div className="flex items-center justify-between gap-3 border-b border-light-border px-4 py-3 dark:border-dark-border">
        <h2 className="text-[15px] font-semibold text-light-text dark:text-dark-text">
          {isLogs ? "App log" : "Alert details"}
        </h2>
        {isLogs ? (
          <button
            type="button"
            className="shrink-0 rounded-md p-1.5 text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
            aria-label="Close app log"
            title="Back to health"
            onClick={backFromLogs}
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
        ) : (
          selectedAlertId !== null && (
            <button
              type="button"
              className="shrink-0 rounded-md p-1.5 text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
              aria-label="Close alert details"
              title="Back to alerts"
              onClick={backToAlerts}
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
          )
        )}
      </div>
      {isLogs ? (
        <LogFeed onBack={backFromLogs} />
      ) : (
        <div className="flex-1 overflow-y-auto p-4 text-[13px] text-light-text dark:text-dark-text">
          {selectedAlertId === null ? (
            <p className="text-light-muted dark:text-dark-muted">
              Select a health alert to see details.
            </p>
          ) : selectedAlert === null ? (
            <>
              <p className="text-light-muted dark:text-dark-muted">
                This alert is no longer available — it may have been dismissed.
              </p>
              <button
                type="button"
                className="mt-4 flex items-center gap-1.5 rounded-md px-2 py-1.5 text-[12px] text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
                onClick={backToAlerts}
              >
                <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
                  <path
                    d="M9 3L5 7l4 4"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
                Back to alerts
              </button>
            </>
          ) : (
            <>
              <div className="flex items-center gap-2">
                <span
                  className={`h-2.5 w-2.5 shrink-0 rounded-full ${TONE_CLASS[selectedAlert.tone]}`}
                  style={{ backgroundColor: "currentColor" }}
                  aria-hidden="true"
                />
                <span className={`text-[13px] font-semibold ${TONE_CLASS[selectedAlert.tone]}`}>
                  {TONE_LABEL[selectedAlert.tone]}
                </span>
              </div>
              <p className="mt-3 leading-relaxed">{selectedAlert.message}</p>
              <dl className="mt-4 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-[12px]">
                <dt className="font-medium text-light-muted dark:text-dark-muted">Severity</dt>
                <dd>{TONE_LABEL[selectedAlert.tone]}</dd>
                <dt className="font-medium text-light-muted dark:text-dark-muted">Received</dt>
                <dd>{new Date(selectedAlert.createdAt).toLocaleString()}</dd>
              </dl>
              <div className="mt-5 flex flex-col gap-2">
                {selectedAlert.action && (
                  <button
                    type="button"
                    className="rounded-md bg-[var(--color-green)] px-3 py-2 text-[12px] font-semibold text-white transition-colors hover:bg-[var(--color-green-dark)]"
                    onClick={() => {
                      selectedAlert.action?.onClick()
                      dismissAlert(selectedAlert.id)
                    }}
                  >
                    {selectedAlert.action.label}
                  </button>
                )}
                <button
                  type="button"
                  className="rounded-md border border-light-border px-3 py-2 text-[12px] font-medium hover:bg-black/5 dark:border-dark-border dark:hover:bg-white/10"
                  onClick={() => dismissAlert(selectedAlert.id)}
                >
                  Dismiss alert
                </button>
                <button
                  type="button"
                  className="flex items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-[12px] text-light-muted hover:bg-black/5 dark:text-dark-muted dark:hover:bg-white/10"
                  onClick={backToAlerts}
                >
                  <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
                    <path
                      d="M9 3L5 7l4 4"
                      stroke="currentColor"
                      strokeWidth="1.5"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                    />
                  </svg>
                  Back to alerts
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </aside>
  )
}
