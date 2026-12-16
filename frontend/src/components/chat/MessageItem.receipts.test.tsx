// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { act } from "react-dom/test-utils"
import { createRoot, type Root } from "react-dom/client"
import type { Message } from "../../store/types"

const PEER_CHAT = "15550000001@s.whatsapp.net"
const GROUP_CHAT = "120363000000000001@g.us"

// Shared mutable state for the module mocks below; vi.hoisted keeps it
// available before the hoisted vi.mock factories run.
const h = vi.hoisted(() => ({
  chatsById: new Map<string, { participantJIDs?: string[] }>(),
  contacts: {} as Record<string, { name?: string; senderColor?: string }>,
  getSenderInfo: vi.fn(async () => ({ name: "", color: "" })),
  addNotification: vi.fn(),
  addReactionToMessage: vi.fn(),
  entries: {} as Record<
    string,
    { phase?: string; downloaded?: number; total?: number; percent?: number }
  >,
}))

// No backend in jsdom: stub every RPC MessageItem or the self helper imports.
vi.mock("../../../bindings/github.com/lugvitc/amazingwhats/api/api.js", () => ({
  DownloadMediaToFile: vi.fn(),
  EditMessage: vi.fn(),
  GetCachedAvatar: vi.fn(async () => ""),
  GetPollVotes: vi.fn(),
  RevokeMessage: vi.fn(),
  DeleteForMe: vi.fn(),
  SendReaction: vi.fn(),
  NewsletterSendReaction: vi.fn(),
  SetMessagePinned: vi.fn(),
  AcceptGroupInviteLink: vi.fn(),
  StarMessage: vi.fn(),
  GetMyJID: vi.fn(async () => ""),
}))

// The children are not what this suite is about; ticks are rendered by
// MessageItem itself. Keeping them out avoids mounting portals and RPC hooks.
vi.mock("./MessageMenu", () => ({ MessageMenu: () => null }))
vi.mock("./Reactions", () => ({ ReactionBubble: () => null, ReactionDetails: () => null }))
vi.mock("./ReaderDetails", () => ({ ReaderDetails: () => null }))
vi.mock("./QuotedMessage", () => ({ QuotedMessage: () => null }))
vi.mock("./LinkPreview", () => ({ LinkPreview: () => null }))
vi.mock("./ForwardDialog", () => ({ ForwardDialog: () => null }))
vi.mock("./PollVoteDialog", () => ({ PollVoteDialog: () => null }))
vi.mock("./MediaContent", () => ({ MediaContent: () => null }))
vi.mock("./DownloadProgress", () => ({ DownloadProgress: () => null }))
vi.mock("@/components/common/ConfirmDialog", () => ({ default: () => null }))

vi.mock("../../store", () => ({
  useChatStore: Object.assign(
    (selector: (state: unknown) => unknown) => selector({ chatsById: h.chatsById }),
    { getState: () => ({ chatsById: h.chatsById }) },
  ),
  useMessageStore: Object.assign(
    (selector: (state: unknown) => unknown) =>
      selector({ addReactionToMessage: h.addReactionToMessage }),
    { getState: () => ({ addReactionToMessage: h.addReactionToMessage }) },
  ),
  useUIStore: Object.assign(
    (selector: (state: unknown) => unknown) => selector({ addNotification: h.addNotification }),
    { getState: () => ({ addNotification: h.addNotification }) },
  ),
}))

vi.mock("../../store/useContactStore", () => ({
  useContactStore: Object.assign(
    (selector: (state: unknown) => unknown) =>
      selector({ contacts: h.contacts, getSenderInfo: h.getSenderInfo }),
    { getState: () => ({ contacts: h.contacts, getSenderInfo: h.getSenderInfo }) },
  ),
}))

vi.mock("../../store/useDownloadProgressStore", () => ({
  useDownloadProgressStore: Object.assign(
    (selector: (state: unknown) => unknown) => selector({ entries: h.entries }),
    { getState: () => ({ entries: h.entries }) },
  ),
}))

import { MessageItem } from "./MessageItem"

function message(overrides: Partial<Message> = {}): Message {
  return {
    type: 0,
    reply_to_message_id: "",
    edited: false,
    forwarded: false,
    reactions: [],
    Info: {
      ID: "m1",
      Timestamp: "2026-01-01T00:00:00Z",
      IsFromMe: true,
      PushName: "",
      Sender: "15551234567@s.whatsapp.net",
      Chat: PEER_CHAT,
    },
    Content: { conversation: "hello" },
    ...overrides,
  }
}

let container: HTMLDivElement
let root: Root

function renderItem(msg: Message, chatId: string, roster?: string[]) {
  h.chatsById.clear()
  if (roster) h.chatsById.set(chatId, { participantJIDs: roster })
  act(() => {
    root.render(
      <MessageItem message={msg} chatId={chatId} sentMediaCache={{ current: new Map() }} />,
    )
  })
}

// The receipt control is the only button whose label is a receipt sentence.
const tick = () =>
  container.querySelector<HTMLButtonElement>(
    'button[aria-label="Message sent"], button[aria-label="Message delivered"], button[aria-label^="Read by"]',
  )

function expectTick(label: string | RegExp, blue: boolean) {
  const el = tick()
  expect(el).not.toBeNull()
  const aria = el!.getAttribute("aria-label") ?? ""
  if (typeof label === "string") expect(aria).toBe(label)
  else expect(aria).toMatch(label)
  expect(el!.className).toContain(blue ? "text-tick-read" : "text-tick-muted")
}

beforeEach(() => {
  ;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  h.chatsById.clear()
  container = document.createElement("div")
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.clearAllMocks()
})

describe("MessageItem receipt ticks", () => {
  it("keeps a self read-self status gray", () => {
    renderItem(message({ receiptStatus: "read-self" }), PEER_CHAT)
    expectTick("Message sent", false)
  })

  it("keeps a self read_self status gray (legacy updateMessageReceipt path)", () => {
    renderItem(message({ receiptStatus: "read_self" }), PEER_CHAT)
    expectTick("Message sent", false)
  })

  it("does not paint blue from a readBy entry that is our own device", () => {
    renderItem(message({ readBy: ["me"] }), PEER_CHAT)
    expectTick("Message sent", false)
  })

  it("paints blue when the peer read a 1:1 message", () => {
    renderItem(message({ readBy: [PEER_CHAT] }), PEER_CHAT)
    expectTick(/^Read by/, true)
  })

  it("paints blue in a group only when every peer read it", () => {
    renderItem(message({ readBy: ["a@s.whatsapp.net", "b@lid"] }), GROUP_CHAT, [
      "a@s.whatsapp.net",
      "b@lid",
    ])
    expectTick(/^Read by/, true)
  })

  it("stays gray in a group when one peer has not read it", () => {
    renderItem(message({ readBy: ["a@s.whatsapp.net"] }), GROUP_CHAT, [
      "a@s.whatsapp.net",
      "b@lid",
    ])
    expectTick("Message delivered", false)
  })

  it("stays gray when the roster and reader use LID vs PN for the same person", () => {
    // Documented limitation: the frontend has no LID<->PN mapping, and phone
    // digits are never used to guess one (they can collide across people).
    renderItem(message({ readBy: ["15550000001@s.whatsapp.net"] }), GROUP_CHAT, ["1234@lid"])
    expectTick("Message delivered", false)
  })

  it("does not let duplicate roster forms make blue impossible", () => {
    renderItem(
      message({ readBy: ["a@s.whatsapp.net", "b@lid"] }),
      GROUP_CHAT,
      ["a@s.whatsapp.net", "A@S.WHATSAPP.NET", "a:7@s.whatsapp.net", "b@lid", "b@lid"],
    )
    expectTick(/^Read by/, true)
  })
})
