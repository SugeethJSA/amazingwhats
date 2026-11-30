import { describe, it, expect } from "vitest"
import { shouldEnterChatsOffline } from "./offlineStart"

describe("shouldEnterChatsOffline", () => {
  it("enters chats with a stored session while still waiting for a status", () => {
    expect(shouldEnterChatsOffline(true, "waiting")).toBe(true)
  })

  it("enters chats with a stored session on an unrecognised status string", () => {
    expect(shouldEnterChatsOffline(true, "some-future-status")).toBe(true)
  })

  it("stays on the pairing screen without a stored session", () => {
    expect(shouldEnterChatsOffline(false, "waiting")).toBe(false)
  })

  it("stays on the pairing screen after an explicit logout", () => {
    expect(shouldEnterChatsOffline(true, "logged_out")).toBe(false)
  })

  it("treats whitespace-padded logout as an explicit logout", () => {
    expect(shouldEnterChatsOffline(true, "  logged_out  ")).toBe(false)
  })

  it.each([
    [null, "waiting"],
    [undefined, "waiting"],
    [1, "waiting"],
    [{}, "waiting"],
    [true, null],
    [true, undefined],
    [true, 42],
    [true, {}],
    [true, ""],
    [true, "   "],
  ])("ignores malformed values (%p, %p)", (session, status) => {
    expect(
      shouldEnterChatsOffline(session as unknown as boolean, status as unknown as string),
    ).toBe(false)
  })
})
