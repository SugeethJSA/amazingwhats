import { useEffect, useState } from "react"
import {
  FetchContacts,
  SendShareContact,
  SearchContacts,
} from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import * as api from "../../../bindings/github.com/lugvitc/amazingwhats/api/models.js"

// Shared keyboard-focus treatment: 2px outline at 2px offset in the global
// --color-focus-ring token (>=3:1 on both canvases). No component-local ring.
const FOCUS_RING =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--color-focus-ring)"

export function ContactShareDialog({ chatId, onClose }: { chatId: string; onClose: () => void }) {
  const [contacts, setContacts] = useState<api.Contact[]>([])
  const [loading, setLoading] = useState(true)
  const [search, setSearch] = useState("")
  const [sendingJid, setSendingJid] = useState("")
  const [error, setError] = useState("")

  useEffect(() => {
    let cancelled = false
    FetchContacts()
      .then(list => {
        if (cancelled) return
        const sorted = (list || []).sort((a, b) =>
          (a.full_name || a.push_name || a.phno).localeCompare(
            b.full_name || b.push_name || b.phno,
          ),
        )
        setContacts(sorted)
      })
      .catch(err => {
        console.error("Failed to load contacts:", err)
        setError("Failed to load contacts")
      })
      .finally(() => !cancelled && setLoading(false))
    return () => {
      cancelled = true
    }
  }, [])

  // Search contacts on the backend when the user types.
  useEffect(() => {
    if (!search.trim()) {
      setContacts(prev => prev)
      return
    }
    let cancelled = false
    const timer = setTimeout(async () => {
      try {
        const results = await SearchContacts(search.trim())
        if (!cancelled) setContacts(results || [])
      } catch (err) {
        console.error("SearchContacts failed:", err)
      }
    }, 200)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [search])

  // Capture-phase ESC so the chat's own ESC handler doesn't fire too.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation()
        onClose()
      }
    }
    window.addEventListener("keydown", onKey, true)
    return () => window.removeEventListener("keydown", onKey, true)
  }, [onClose])

  const share = async (c: api.Contact) => {
    if (sendingJid) return
    const name = c.full_name || c.push_name || c.phno
    setSendingJid(c.jid)
    setError("")
    try {
      await SendShareContact(chatId, name, c.phno)
      onClose()
    } catch (err) {
      console.error("Failed to share contact:", err)
      setError(String(err))
      setSendingJid("")
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50"
      onClick={onClose}
    >
      <div
        className="flex max-h-[70vh] w-[420px] max-w-[90vw] flex-col rounded-xl bg-light-bg p-4 shadow-xl dark:bg-dark-secondary"
        onClick={e => e.stopPropagation()}
      >
        <h2 className="mb-3 text-lg font-medium text-light-text dark:text-dark-text">
          Share contact
        </h2>

        <input
          autoFocus
          className={`w-full rounded-lg border border-light-border dark:border-white/10 bg-transparent px-3 py-2 text-sm text-light-text dark:text-dark-text placeholder:text-light-muted dark:placeholder:text-dark-muted ${FOCUS_RING}`}
          placeholder="Search contacts"
          value={search}
          onChange={e => setSearch(e.target.value)}
        />

        {error && <div className="mt-2 text-xs text-danger-ink">{error}</div>}

        <div className="mt-3 flex-1 overflow-y-auto">
          {loading ? (
            <div className="flex justify-center py-6">
              <div className="h-6 w-6 animate-spin rounded-full border-2 border-green border-t-transparent" />
            </div>
          ) : contacts.length === 0 ? (
            <div className="py-6 text-center text-sm text-light-muted dark:text-dark-muted">
              No contacts found
            </div>
          ) : (
            contacts.map(c => (
              <button
                key={c.jid}
                onClick={() => share(c)}
                disabled={!!sendingJid}
                className={`flex w-full items-center gap-3 rounded-lg px-2 py-2 text-left hover:bg-light-secondary disabled:opacity-50 dark:hover:bg-white/5 ${FOCUS_RING}`}
              >
                <div className="flex-1 min-w-0">
                  <div className="truncate text-sm text-light-text dark:text-dark-text">
                    {c.full_name || c.push_name || c.phno}
                  </div>
                  <div className="truncate text-xs text-light-muted dark:text-dark-muted">
                    {c.phno}
                  </div>
                </div>
                {sendingJid === c.jid && (
                  <div className="h-4 w-4 animate-spin rounded-full border-2 border-green border-t-transparent" />
                )}
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
