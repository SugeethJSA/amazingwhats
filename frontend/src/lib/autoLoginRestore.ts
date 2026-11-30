/**
 * D-AUTOLOGINRESTORE-001: pure retry decision for signing in when the browser
 * reports the network is back online.
 *
 * Login() is guarded by loginMu on the backend side, so duplicate concurrent
 * calls block rather than race. This helper only decides whether an automatic
 * retry is appropriate: never when a session is already stored on disk (that
 * path reconnects on its own), never while a login is already in flight, and
 * never when the app already reports a logged-in/success status. No DOM,
 * bindings, or network access.
 */
export function shouldRetryLoginOnOnline(
  sessionPresent: boolean,
  loginInFlight: boolean,
  status: string,
): boolean {
  if (sessionPresent !== false) return false
  if (loginInFlight !== false) return false
  if (typeof status !== "string") return false
  const normalized = status.trim().toLowerCase()
  if (normalized === "logged_in" || normalized === "success") return false
  return true
}
