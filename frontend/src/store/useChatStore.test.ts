import { beforeEach, describe, expect, it } from "vitest"
import { useChatStore } from "./useChatStore"
import { sortChatItems } from "../lib/chatSort"
import type { ChatItem } from "./types"

const chat = (id: string, timestamp: number, pinned = false): ChatItem => ({
  id,
  name: id,
  subtitle: "",
  type: "contact",
  timestamp,
  pinned,
})

function reset(chats: ChatItem[]) {
  useChatStore.setState({ chatsById: new Map(), chatIds: [], searchTerm: "" })
  useChatStore.getState().setChats(chats)
}

/**
 * Oracle: the production stable sorter over the current display order with the
 * updated chat appended last. Appending last mirrors the store's upper-bound
 * (ties-after) binary insertion, so this catches any divergence between the
 * O(n) re-insert and the O(n log n) sort.
 */
function oracleIds(updatedId: string, timestamp: number): string[] {
  const { chatIds, chatsById } = useChatStore.getState()
  const others = chatIds.filter(id => id !== updatedId).map(id => chatsById.get(id)!)
  const updated = { ...chatsById.get(updatedId)!, timestamp }
  return sortChatItems([...others, updated]).map(c => c.id)
}

describe("useChatStore.updateChatLastMessage", () => {
  beforeEach(() => reset([]))

  it("re-inserts by recency with pinned-first, matching sortChatItems", () => {
    reset([
      chat("p1", 100, true),
      chat("p2", 50, true),
      chat("a", 90),
      chat("b", 10),
      chat("c", 5),
    ])
    expect(useChatStore.getState().chatIds).toEqual(["p1", "p2", "a", "b", "c"])

    useChatStore.getState().updateChatLastMessage("b", "new", 200)
    expect(useChatStore.getState().chatIds).toEqual(["p1", "p2", "b", "a", "c"])
    expect(useChatStore.getState().chatIds).toEqual(oracleIds("b", 200))

    // A pinned chat still cannot move below an unpinned one, even with a
    // smaller timestamp than the unpinned top chat.
    useChatStore.getState().updateChatLastMessage("p2", "pinned bump", 3)
    expect(useChatStore.getState().chatIds).toEqual(["p1", "p2", "b", "a", "c"])
    expect(useChatStore.getState().chatIds).toEqual(oracleIds("p2", 3))
  })

  it("moves a chat that went stale back down, matching sortChatItems", () => {
    reset([chat("a", 300), chat("b", 200), chat("c", 100)])
    useChatStore.getState().updateChatLastMessage("a", "old", 50)
    expect(useChatStore.getState().chatIds).toEqual(["b", "c", "a"])
    expect(useChatStore.getState().chatIds).toEqual(oracleIds("a", 50))
  })

  it("keeps equal-timestamp ties stable, placing the updated chat after its equals", () => {
    reset([chat("a", 100), chat("b", 100), chat("c", 100), chat("d", 100)])
    expect(useChatStore.getState().chatIds).toEqual(["a", "b", "c", "d"])

    useChatStore.getState().updateChatLastMessage("b", "tie", 100)
    expect(useChatStore.getState().chatIds).toEqual(["a", "c", "d", "b"])
    expect(useChatStore.getState().chatIds).toEqual(oracleIds("b", 100))
  })

  it("never drops or duplicates ids across repeated updates", () => {
    const chats = [chat("a", 1), chat("b", 2, true), chat("c", 3), chat("d", 4)]
    reset(chats)
    const timestamps = [10, 4, 100, 2, 50, 1]

    timestamps.forEach((timestamp, i) => {
      const id = chats[i % chats.length].id
      useChatStore.getState().updateChatLastMessage(id, `m${i}`, timestamp)

      const { chatIds, chatsById } = useChatStore.getState()
      expect(chatIds.length).toBe(chatsById.size)
      expect(new Set(chatIds).size).toBe(chatIds.length)
      expect(new Set(chatIds)).toEqual(new Set(chatsById.keys()))
      expect(chatIds).toEqual(oracleIds(id, timestamp))
    })
  })

  it("keeps the survivors in order when removeChat deletes a chat", () => {
    reset([chat("p", 10, true), chat("a", 90), chat("b", 80), chat("c", 70)])
    useChatStore.getState().updateChatLastMessage("c", "bump", 95)
    const before = useChatStore.getState().chatIds.slice()
    expect(before).toEqual(["p", "c", "a", "b"])

    useChatStore.getState().removeChat("c")
    expect(useChatStore.getState().chatIds).toEqual(before.filter(id => id !== "c"))
    expect(useChatStore.getState().chatsById.has("c")).toBe(false)
  })

  it("inserts an id that is in the map but missing from chatIds", () => {
    const all = [chat("a", 300), chat("b", 200), chat("late", 100)]
    useChatStore.setState({
      chatsById: new Map(all.map(c => [c.id, c])),
      chatIds: ["a", "b"],
    })

    useChatStore.getState().updateChatLastMessage("late", "late", 250)
    const { chatIds } = useChatStore.getState()
    expect(chatIds.filter(id => id === "late")).toHaveLength(1)
    expect(chatIds).toEqual(oracleIds("late", 250))
  })
})
