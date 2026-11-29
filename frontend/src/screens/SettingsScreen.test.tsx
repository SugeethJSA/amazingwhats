// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act } from "react-dom/test-utils"
import { createRoot, type Root } from "react-dom/client"

// No Wails runtime in jsdom: stub the bindings so no RPC/network is attempted.
vi.mock("../../bindings/github.com/lugvitc/amazingwhats/api/api.js", () => ({
  GetProfile: vi.fn(() => Promise.resolve(null)),
  GetSelfAvatar: vi.fn(() => Promise.resolve("")),
}))
vi.mock("../../bindings/github.com/lugvitc/amazingwhats/api/models.js", () => ({}))

// The shell test only cares about the Categories sheet; the individual
// settings screens have their own concerns.
vi.mock("./settingscreens/GeneralSettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/AccountSettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/BusinessSettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/PrivacySettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/ChatsSettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/NotificationsSettingsScreen", () => ({ default: () => null }))
vi.mock("./settingscreens/KeyBoardShortCuts", () => ({ default: () => null }))
vi.mock("./settingscreens/HelpAndFeedback", () => ({ default: () => null }))
vi.mock("./settingscreens/LogOut", () => ({ default: () => null }))
vi.mock("./settingscreens/AdvancedScreen", () => ({ default: () => null }))

vi.mock("../assets/svgs/settings_icons", () => {
  const noIcon = () => null
  return {
    AccountIcon: noIcon,
    BackIcon: noIcon,
    BellIcon: noIcon,
    ChatIcon: noIcon,
    DotsIcon: noIcon,
    HelpIcon: noIcon,
    KeyboardIcon: noIcon,
    LockIcon: noIcon,
    LogoutIcon: noIcon,
    SearchIcon: noIcon,
    SettingsIcon: noIcon,
    UserIcon: noIcon,
  }
})

import { SettingsScreen } from "./SettingsScreen"
import { useUIStore } from "../store/useUIStore"
import { useSelfAvatarStore } from "../store/useSelfAvatarStore"

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  useUIStore.setState({ settingsCategoryIntent: null })
  useSelfAvatarStore.setState({ selfAvatar: undefined })
  container = document.createElement("div")
  document.body.appendChild(container)
  root = createRoot(container)
  act(() => {
    root.render(<SettingsScreen onBack={vi.fn()} />)
  })
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function click(el: Element) {
  act(() => {
    el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }))
  })
}

function key(el: Element, k: string, init: KeyboardEventInit = {}) {
  act(() => {
    el.dispatchEvent(
      new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init }),
    )
  })
}

function trigger(): HTMLButtonElement {
  return container.querySelector(
    'button[aria-label="Open settings categories"]',
  ) as HTMLButtonElement
}

function openSheet(): HTMLButtonElement {
  const button = trigger()
  button.focus()
  click(button)
  return button
}

function dialog(): HTMLDivElement | null {
  return container.querySelector('[role="dialog"]') as HTMLDivElement | null
}

function focusables(sheet: HTMLElement): HTMLElement[] {
  return Array.from(
    sheet.querySelectorAll<HTMLElement>('button:not([disabled]), input:not([disabled])'),
  )
}

describe("SettingsScreen narrow-window Categories sheet", () => {
  it("moves focus into the sheet when it opens", () => {
    openSheet()
    const sheet = dialog()

    expect(sheet).toBeTruthy()
    expect(sheet!.contains(document.activeElement)).toBe(true)
  })

  it("traps Tab inside the sheet in both directions", () => {
    openSheet()
    const sheet = dialog()!
    const items = focusables(sheet)
    expect(items.length).toBeGreaterThan(1)

    const first = items[0]
    const last = items[items.length - 1]

    last.focus()
    key(last, "Tab")
    expect(document.activeElement).toBe(first)

    first.focus()
    key(first, "Tab", { shiftKey: true })
    expect(document.activeElement).toBe(last)
  })

  it("Escape closes the sheet, restores trigger focus and keeps the selection", () => {
    const button = openSheet()
    expect(dialog()).toBeTruthy()

    key(document.activeElement ?? document.body, "Escape")

    expect(dialog()).toBeNull()
    expect(document.activeElement).toBe(button)
    expect(trigger().textContent).toContain("Settings")
  })

  it("selecting a category closes the sheet and keeps the chosen category", () => {
    openSheet()
    const sheet = dialog()!
    const chatsButton = Array.from(sheet.querySelectorAll("button")).find(b =>
      b.textContent?.includes("Chats"),
    ) as HTMLButtonElement
    expect(chatsButton).toBeTruthy()

    click(chatsButton)

    expect(dialog()).toBeNull()
    expect(trigger().textContent).toContain("Chats")
  })
})
