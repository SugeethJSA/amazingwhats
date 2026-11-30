import {
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react"
import { verifyPin } from "../store/useAppSettingsStore"

/**
 * Full-window LOCAL device lock. It verifies the PIN against the salted hash
 * held in AppSettings using Web Crypto; it does not encrypt anything and is
 * not a WhatsApp account feature. There is no dismissal path other than a
 * correct PIN. The unlocked state lives only in App's memory (see App.tsx):
 * a reload re-locks while App lock is enabled.
 */
export interface LockScreenProps {
  /** Random hex salt persisted alongside the PIN hash. */
  salt: string
  /** Hex salted SHA-256 digest of the PIN. Never the PIN itself. */
  hash: string
  /** Called only after a correct PIN; the parent clears its in-memory lock. */
  onUnlock: () => void
}

const FOCUS_RING =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--color-focus-ring)"

const LOCK_ICON = (
  <svg
    viewBox="0 0 24 24"
    width="26"
    height="26"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.7"
    strokeLinecap="round"
    strokeLinejoin="round"
    aria-hidden="true"
  >
    <rect x="4" y="10" width="16" height="11" rx="2" />
    <path d="M8 10V7a4 4 0 0 1 8 0v3" />
    <path d="M12 14v3" />
  </svg>
)

export function LockScreen({ salt, hash, onUnlock }: LockScreenProps) {
  const [pin, setPin] = useState("")
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const previousFocusRef = useRef<HTMLElement | null>(null)

  // Grab whatever had focus before the overlay took it, and put it back on a
  // successful unlock. This keeps keyboard users where they left off.
  useEffect(() => {
    previousFocusRef.current = document.activeElement as HTMLElement | null
    inputRef.current?.focus()
  }, [])

  const finishUnlock = () => {
    setPin("")
    setError("")
    const previous = previousFocusRef.current
    previousFocusRef.current = null
    if (previous && document.contains(previous)) previous.focus()
    else document.getElementById("main-content")?.focus()
    onUnlock()
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (busy) return
    setError("")
    if (!/^\d{4,8}$/.test(pin)) {
      setError("Enter your 4–8 digit PIN.")
      inputRef.current?.focus()
      return
    }
    setBusy(true)
    const ok = await verifyPin(pin, salt, hash)
    setBusy(false)
    if (ok) {
      finishUnlock()
      return
    }
    // No fabricated success: a wrong PIN clears the field and says so.
    setPin("")
    setError("Incorrect PIN. Try again.")
    inputRef.current?.focus()
  }

  // Keep Tab inside the modal so the screen underneath cannot be operated.
  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "Tab") return
    const focusables = dialogRef.current?.querySelectorAll<HTMLElement>(
      "input:not([disabled]), button:not([disabled])",
    )
    if (!focusables || focusables.length === 0) return
    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault()
      first.focus()
    }
  }

  return (
    <div
      className="fixed inset-0 z-[10000] flex items-center justify-center bg-light-secondary p-4 dark:bg-dark-bg"
      role="presentation"
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="app-lock-title"
        aria-describedby="app-lock-description"
        onKeyDown={handleKeyDown}
        className="w-full max-w-sm rounded-2xl border border-light-border bg-light-bg p-6 shadow-xl dark:border-dark-border dark:bg-dark-secondary"
        style={{ fontFamily: "Inter, system-ui, sans-serif" }}
      >
        <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-green/10 text-green">
          {LOCK_ICON}
        </div>
        <h2
          id="app-lock-title"
          className="text-lg font-semibold tracking-tight text-light-text dark:text-dark-text"
        >
          App locked
        </h2>
        <p
          id="app-lock-description"
          className="mt-1 text-[13px] leading-snug text-light-muted dark:text-dark-muted"
        >
          Enter your PIN to continue. This is a local device lock — it does not encrypt your data
          and is not a WhatsApp account feature.
        </p>

        <form onSubmit={handleSubmit} className="mt-5 flex flex-col gap-3">
          <label className="block">
            <span className="mb-1.5 block text-[12px] font-semibold uppercase tracking-wide text-light-muted dark:text-dark-muted">
              PIN
            </span>
            <input
              ref={inputRef}
              type="password"
              inputMode="numeric"
              autoComplete="off"
              maxLength={8}
              value={pin}
              aria-label="App lock PIN"
              aria-invalid={error ? true : undefined}
              aria-describedby={error ? "app-lock-error" : undefined}
              placeholder="4–8 digits"
              onChange={event => setPin(event.target.value.replace(/\D/g, ""))}
              className={`w-full rounded-xl border border-black/[0.08] bg-light-bg px-3 py-2.5 text-sm tracking-widest text-light-text placeholder:text-light-muted dark:border-white/[0.1] dark:bg-transparent dark:text-dark-text dark:placeholder:text-dark-muted ${FOCUS_RING}`}
            />
          </label>

          {error && (
            <p
              id="app-lock-error"
              role="alert"
              className="text-[13px] font-medium text-danger-ink dark:text-red-400"
            >
              {error}
            </p>
          )}

          <button
            type="submit"
            disabled={busy}
            className={`inline-flex min-h-10 items-center justify-center rounded-xl bg-green px-4 py-2 text-sm font-semibold text-action-ink hover:bg-green-hover disabled:cursor-not-allowed disabled:opacity-40 ${FOCUS_RING}`}
          >
            {busy ? "Checking…" : "Unlock"}
          </button>
        </form>
      </div>
    </div>
  )
}

export default LockScreen
