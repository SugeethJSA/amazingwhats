import { describe, it, expect } from "vitest"
import { shouldRetryLoginOnOnline } from "./autoLoginRestore"

describe("shouldRetryLoginOnOnline", () => {
  it("retries when no session, not in flight, and not logged in", () => {
    expect(shouldRetryLoginOnOnline(false, false, "logged_out")).toBe(true)
  })

  it("does not retry when a session is stored", () => {
    expect(shouldRetryLoginOnOnline(true, false, "logged_out")).toBe(false)
  })

  it("does not retry while a login is in flight", () => {
    expect(shouldRetryLoginOnOnline(false, true, "logged_out")).toBe(false)
  })

  it.each(["logged_in", "success", "  LOGGED_IN  ", "  Success  "])(
    "does not retry on already-healthy status %p",
    status => {
      expect(shouldRetryLoginOnOnline(false, false, status)).toBe(false)
    },
  )

  it.each(["logged_out", "error: Unable to sign in. Please try again.", "waiting", "connecting", "disconnected", ""])(
    "retries on status %p",
    status => {
      expect(shouldRetryLoginOnOnline(false, false, status)).toBe(true)
    },
  )

  it.each([null, undefined, 1, {}, true])(
    "rejects malformed sessionPresent/loginInFlight (%p)",
    value => {
      expect(
        shouldRetryLoginOnOnline(value as unknown as boolean, false, "logged_out"),
      ).toBe(false)
      expect(
        shouldRetryLoginOnOnline(false, value as unknown as boolean, "logged_out"),
      ).toBe(false)
    },
  )

  it.each([null, undefined, 42, {}, true])(
    "rejects non-string status (%p)",
    value => {
      expect(
        shouldRetryLoginOnOnline(false, false, value as unknown as string),
      ).toBe(false)
    },
  )
})