import { beforeEach, describe, expect, it } from "vitest"
import { useMessageStore } from "./useMessageStore"
import type { Message } from "./types"

const CHAT = "15551234567@s.whatsapp.net"
const MY_JID = "15551234567@s.whatsapp.net"
const PEER = "15550000001@s.whatsapp.net"
const PEER_2 = "15550000002@s.whatsapp.net"

function message(id: string, overrides: Partial<Message> = {}): Message {
  return {
    type: 0,
    reply_to_message_id: "",
    edited: false,
    forwarded: false,
    reactions: [],
    Info: {
      ID: id,
      Timestamp: "2026-01-01T00:00:00Z",
      IsFromMe: true,
      PushName: "",
      Sender: MY_JID,
      Chat: CHAT,
    },
    ...overrides,
  }
}

function seed(...messages: Message[]) {
  useMessageStore.setState({ messages: { [CHAT]: messages } })
}

const chatMessages = () => useMessageStore.getState().messages[CHAT]
const byId = (id: string) => chatMessages().find(m => m.Info.ID === id)!

describe("useMessageStore receipts", () => {
  beforeEach(() => {
    useMessageStore.setState({ messages: {} })
  })

  const receipt = (ids: string[], status: string, sender = PEER) =>
    useMessageStore.getState().applyReceipt(CHAT, ids, status, sender, MY_JID)

  it("moves a sent message to delivered", () => {
    seed(message("m1"))
    receipt(["m1"], "delivered")
    expect(byId("m1").receiptStatus).toBe("delivered")
    expect(byId("m1").deliveredTo).toEqual([PEER])
  })

  it("moves a delivered message to read", () => {
    seed(message("m1", { receiptStatus: "delivered", deliveredTo: [PEER] }))
    receipt(["m1"], "read")
    expect(byId("m1").receiptStatus).toBe("read")
    expect(byId("m1").readBy).toEqual([PEER])
  })

  it("never downgrades read when a delivery ack arrives later", () => {
    seed(message("m1"))
    receipt(["m1"], "read")
    receipt(["m1"], "delivered", PEER_2)
    expect(byId("m1").receiptStatus).toBe("read")
    // The late delivery is still recorded for reader details.
    expect(byId("m1").deliveredTo).toEqual([PEER_2])
  })

  it("ignores receipts from our own device", () => {
    seed(message("m1"))
    receipt(["m1"], "read", MY_JID)
    // Same account, different device suffix.
    receipt(["m1"], "read", "15551234567:3@s.whatsapp.net")
    expect(byId("m1").receiptStatus).toBeUndefined()
    expect(byId("m1").readBy).toBeUndefined()
  })

  it("ignores self receipt categories regardless of sender", () => {
    seed(message("m1"))
    receipt(["m1"], "read-self", PEER)
    expect(byId("m1").receiptStatus).toBeUndefined()
    expect(byId("m1").readBy).toBeUndefined()
  })

  it("dedupes the same reader across JID forms", () => {
    seed(message("m1"))
    receipt(["m1"], "read", PEER)
    receipt(["m1"], "read", "15550000001:7@s.whatsapp.net")
    receipt(["m1"], "read", "15550000001@lid")
    expect(byId("m1").readBy).toHaveLength(1)
  })

  it("ignores receipts for messages we did not send", () => {
    seed(message("m1", { Info: { ...message("m1").Info, IsFromMe: false } }))
    receipt(["m1"], "read")
    expect(byId("m1").receiptStatus).toBeUndefined()
    expect(byId("m1").readBy).toBeUndefined()
  })

  it("replaces the messages array and message object on a receipt", () => {
    seed(message("m1"))
    const before = chatMessages()
    receipt(["m1"], "delivered")
    const after = chatMessages()
    expect(after).not.toBe(before)
    expect(after[0]).not.toBe(before[0])
  })

  it("updateMessageReceipt also replaces the array", () => {
    seed(message("m1"))
    const before = chatMessages()
    useMessageStore.getState().updateMessageReceipt(CHAT, "m1", "read")
    const after = chatMessages()
    expect(after).not.toBe(before)
    expect(byId("m1").receiptStatus).toBe("read")
  })
})
