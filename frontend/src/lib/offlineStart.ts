/**
 * D-OFFLINESTART-001: pure startup decision for opening the app offline.
 *
 * The backend's `IsLoggedIn()` reflects the *live* socket, so it is false while
 * offline even when credentials are stored on disk. A stored session is a
 * separate fact: when one exists the app may open straight into cached chats
 * instead of flashing the QR pairing screen. An explicit logout must always
 * keep the pairing flow, and malformed inputs never grant entry.
 *
 * No DOM, no bindings, no network: this only decides from values supplied by
 * the caller.
 */
export function shouldEnterChatsOffline(sessionPresent: boolean, status: string): boolean {
  if (typeof sessionPresent !== "boolean" || !sessionPresent) return false
  if (typeof status !== "string" || status.trim() === "") return false
  return status.trim() !== "logged_out"
}
