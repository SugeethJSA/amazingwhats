// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act } from "react-dom/test-utils"
import { createRoot, type Root } from "react-dom/client"

vi.mock("../../../bindings/github.com/lugvitc/amazingwhats/api/api.js", () => ({
  ListStarredMessages: vi.fn(),
}))
vi.mock("../../lib/wailsRuntime", () => ({
  EventsOn: vi.fn(() => () => {}),
  EventsEmit: vi.fn(),
}))
vi.mock("../../store/useChatStore", () => ({
  useChatStore: {
    getState: () => ({ getChat: () => undefined, selectChat: vi.fn(), clearUnreadCount: vi.fn() }),
  },
}))
vi.mock("../../store/useMessageStore", () => ({
  useMessageStore: { getState: () => ({ setActiveChatId: vi.fn() }) },
}))
vi.mock("../../store/useUIStore", () => ({
  useUIStore: { getState: () => ({ setFocusMessageId: vi.fn(), setSidebarView: vi.fn() }) },
}))
vi.mock("../../assets/svgs/header_icons", () => ({ GoBackIcon: () => null }))

import { StarredMessagesView } from "./StarredMessagesView"
import { ListStarredMessages } from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"

function row(overrides: Partial<Record<string, unknown>> = {}) {
  return {
    chat_jid: "a@c.us",
    message_id: "m1",
    sender_jid: "b@c.us",
    timestamp: 1000,
    text: "hello",
    is_from_me: false,
    has_media: false,
    media_type: 0,
    edited: false,
    forwarded: false,
    chat_name: "Alice",
    starred_at: 1000,
    ...overrides,
  }
}

let container: HTMLDivElement
let root: Root

async function flush() {
  await act(async () => {
    await new Promise(resolve => setTimeout(resolve, 0))
  })
}

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  container = document.createElement("div")
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.clearAllMocks()
})

describe("StarredMessagesView", () => {
  it("renders real rows from ListStarredMessages", async () => {
    ;(ListStarredMessages as unknown as ReturnType<typeof vi.fn>).mockResolvedValue([row()])
    act(() => {
      root.render(<StarredMessagesView onClose={vi.fn()} />)
    })
    await flush()
    expect(container.textContent).toContain("hello")
    expect(container.textContent).toContain("Alice")
    const openBtns = container.querySelectorAll('[aria-label="Open starred message"]')
    expect(openBtns.length).toBe(1)
  })

  it("shows honest empty state with no fabricated rows", async () => {
    ;(ListStarredMessages as unknown as ReturnType<typeof vi.fn>).mockResolvedValue([])
    act(() => {
      root.render(<StarredMessagesView onClose={vi.fn()} />)
    })
    await flush()
    expect(container.textContent).toContain("No starred messages yet")
    const openBtns = container.querySelectorAll('[aria-label="Open starred message"]')
    expect(openBtns.length).toBe(0)
  })

  it("shows friendly error and retry on failure", async () => {
    ;(ListStarredMessages as unknown as ReturnType<typeof vi.fn>).mockRejectedValue(
      new Error("boom"),
    )
    act(() => {
      root.render(<StarredMessagesView onClose={vi.fn()} />)
    })
    await flush()
    expect(container.textContent).toContain("We couldn't load starred messages")
    expect(container.textContent).toContain("Try again")
  })

  it("refreshes on wa:starred_updated DOM event", async () => {
    const fn = ListStarredMessages as unknown as ReturnType<typeof vi.fn>
    fn.mockResolvedValueOnce([row()])
    act(() => {
      root.render(<StarredMessagesView onClose={vi.fn()} />)
    })
    await flush()
    expect(container.textContent).toContain("hello")

    fn.mockResolvedValueOnce([row(), row({ message_id: "m2", text: "world" })])
    act(() => {
      window.dispatchEvent(new CustomEvent("wa:starred_updated"))
    })
    await flush()
    expect(container.textContent).toContain("world")
  })

  it("calls onClose on Escape", async () => {
    ;(ListStarredMessages as unknown as ReturnType<typeof vi.fn>).mockResolvedValue([])
    const onClose = vi.fn()
    act(() => {
      root.render(<StarredMessagesView onClose={onClose} />)
    })
    await flush()
    act(() => {
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }))
    })
    expect(onClose).toHaveBeenCalled()
  })
})
