import { create } from "zustand"
import { useShallow } from "zustand/react/shallow"
import { useCallback } from "react"
import type { ChatItem } from "./types"
import { sortChatItems } from "../lib/chatSort"

/**
 * Same ordering as sortChatItems (pinned first, then newest activity first).
 * Kept here so an incoming message can be repositioned in O(log n) instead of
 * re-sorting the entire list. Keep the two in sync if the display order changes.
 */
function compareChatItems(a: ChatItem, b: ChatItem): number {
  if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1
  return (b.timestamp || 0) - (a.timestamp || 0)
}

/**
 * Callers outside the chat list (call rows, notifications, group joins) are
 * untrusted. Keep ids JID-shaped and display names bounded; an absent real name
 * falls back to the JID's local part, never to invented text.
 */
const EXTERNAL_JID_RE = /^[A-Za-z0-9._@-]+@[A-Za-z0-9.-]+$/

function externalChatName(name: string, jid: string): string {
  const clean =
    typeof name === "string"
      ? name
          .replace(/[\u0000-\u001f\u007f]/g, "")
          .trim()
          .slice(0, 120)
      : ""
  return clean || jid.split("@")[0] || jid
}

/**
 * Upper-bound insertion point: before the first item that sorts strictly after
 * `item`, so equal-timestamp chats keep their prior relative order.
 */
function findInsertIndex(ids: string[], item: ChatItem, byId: Map<string, ChatItem>): number {
  let lo = 0
  let hi = ids.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    const other = byId.get(ids[mid])
    // A missing id should not block insertion; treat it as sorting before.
    if (!other || compareChatItems(other, item) <= 0) lo = mid + 1
    else hi = mid
  }
  return lo
}

interface ChatStore {
  // Use a Map for O(1) lookups and granular updates
  chatsById: Map<string, ChatItem>
  // Keep ordered list of chat IDs for rendering order
  chatIds: string[]
  selectedChatId: string | null
  selectedChatName: string
  selectedChatAvatar?: string
  selectedChatSender?: string
  searchTerm: string
  // Actions
  setChats: (chats: ChatItem[]) => void
  selectChat: (chat: ChatItem | null) => void
  openChatFromExternal: (jid: string, name: string, avatar?: string) => void
  setSearchTerm: (term: string) => void
  updateChatLastMessage: (
    chatId: string,
    message: string,
    timestamp?: number,
    sender?: string,
    isFromMe?: boolean,
  ) => void
  updateSingleChat: (chatId: string, updates: Partial<ChatItem>) => void
  resortChats: () => void
  incrementUnreadCount: (chatId: string) => void
  clearUnreadCount: (chatId: string) => void
  getChat: (chatId: string) => ChatItem | undefined
  removeChat: (chatId: string) => void
}

export const useChatStore = create<ChatStore>((set, get) => ({
  chatsById: new Map(),
  chatIds: [],
  selectedChatId: null,
  selectedChatName: "",
  selectedChatAvatar: undefined,
  selectedChatSender: undefined,
  searchTerm: "",

  setChats: chats =>
    set(state => {
      const newChatsById = new Map<string, ChatItem>()

      for (const chat of chats) {
        const prev = state.chatsById.get(chat.id)
        if (prev) {
          newChatsById.set(chat.id, {
            ...chat,
            unreadCount: prev.unreadCount || 0,
            avatar: prev.avatar,
            communityAvatar: prev.communityAvatar,
          })
        } else {
          newChatsById.set(chat.id, chat)
        }
      }

      const newChatIds = sortChatItems([...newChatsById.values()]).map(c => c.id)
      return { chatsById: newChatsById, chatIds: newChatIds }
    }),

  selectChat: chat =>
    set({
      selectedChatId: chat?.id || null,
      selectedChatName: chat?.name || "",
      selectedChatAvatar: chat?.avatar,
      selectedChatSender: chat?.sender,
    }),

  // Open a conversation referenced from outside the chat list (e.g. a call
  // row). selectChat alone only changes the selection, so the call and its
  // chat stayed as two separate entries. This upserts a real ChatItem keyed by
  // JID into chatsById/chatIds, then selects it. An existing chat is filled in
  // only where data was missing, never duplicated or replaced with a weaker
  // name/avatar. No messages or history are invented here: ChatDetail loads
  // the real ones when the chat is selected.
  openChatFromExternal: (jid, name, avatar) =>
    set(state => {
      const id = typeof jid === "string" ? jid.trim() : ""
      if (!id || id.length > 256 || !EXTERNAL_JID_RE.test(id)) return state

      const existing = state.chatsById.get(id)
      const chat: ChatItem = existing
        ? {
            ...existing,
            name: existing.name || externalChatName(name, id),
            avatar: existing.avatar || avatar,
          }
        : {
            id,
            name: externalChatName(name, id),
            subtitle: "",
            type: id.endsWith("@g.us") ? "group" : "contact",
            avatar,
            timestamp: 0,
          }

      const newChatsById = new Map(state.chatsById)
      newChatsById.set(id, chat)

      // Only pinned/timestamp affect order. Both are unchanged for an existing
      // chat, so its position stays valid; a new chat is spliced in using the
      // same comparator sortChatItems uses.
      let newChatIds = state.chatIds
      if (!existing) {
        newChatIds = state.chatIds.slice()
        newChatIds.splice(findInsertIndex(newChatIds, chat, newChatsById), 0, id)
      }

      return {
        chatsById: newChatsById,
        chatIds: newChatIds,
        selectedChatId: id,
        selectedChatName: chat.name,
        selectedChatAvatar: chat.avatar,
        selectedChatSender: chat.sender,
      }
    }),

  setSearchTerm: term => set({ searchTerm: term }),

  // Recompute display order (pinned first, then recency) after an in-place
  // update like an optimistic pin toggle.
  resortChats: () =>
    set(state => ({
      chatIds: sortChatItems([...state.chatsById.values()]).map(c => c.id),
    })),

  // Update only a single chat without replacing the entire Map
  updateSingleChat: (chatId, updates) =>
    set(state => {
      const existingChat = state.chatsById.get(chatId)
      if (!existingChat) return state

      const newChatsById = new Map(state.chatsById)
      newChatsById.set(chatId, { ...existingChat, ...updates })

      return { chatsById: newChatsById }
    }),

  updateChatLastMessage: (chatId, message, timestamp, sender, isFromMe) =>
    set(state => {
      const existingChat = state.chatsById.get(chatId)
      if (!existingChat) return state

      const updated: ChatItem = {
        ...existingChat,
        subtitle: message,
        timestamp: timestamp || Date.now(),
        sender: sender !== undefined ? sender : existingChat.sender,
        isFromMe: isFromMe !== undefined ? isFromMe : existingChat.isFromMe,
      }

      const newChatsById = new Map(state.chatsById)
      newChatsById.set(chatId, updated)

      // Only `timestamp` can affect display order here (pin status is
      // unchanged), so splice the one moved id into place. This is O(n) for
      // the array copy but avoids the O(n log n) full sort on every message,
      // and never adds or drops ids.
      const oldIndex = state.chatIds.indexOf(chatId)
      if (oldIndex === -1) {
        // Defensive: keep the map and order list consistent if an id ever
        // arrives before its order entry exists.
        const newChatIds = state.chatIds.slice()
        newChatIds.splice(findInsertIndex(newChatIds, updated, newChatsById), 0, chatId)
        return { chatsById: newChatsById, chatIds: newChatIds }
      }
      const newChatIds = state.chatIds.slice()
      newChatIds.splice(oldIndex, 1)
      newChatIds.splice(findInsertIndex(newChatIds, updated, newChatsById), 0, chatId)
      return { chatsById: newChatsById, chatIds: newChatIds }
    }),

  incrementUnreadCount: chatId =>
    set(state => {
      const existingChat = state.chatsById.get(chatId)
      if (!existingChat) return state

      const newChatsById = new Map(state.chatsById)
      newChatsById.set(chatId, {
        ...existingChat,
        unreadCount: (existingChat.unreadCount || 0) + 1,
      })

      return { chatsById: newChatsById }
    }),

  clearUnreadCount: chatId =>
    set(state => {
      const existingChat = state.chatsById.get(chatId)
      if (!existingChat) return state

      const newChatsById = new Map(state.chatsById)
      newChatsById.set(chatId, { ...existingChat, unreadCount: 0 })

      return { chatsById: newChatsById }
    }),

  getChat: chatId => get().chatsById.get(chatId),

  removeChat: chatId =>
    set(state => {
      if (!state.chatsById.has(chatId)) return state
      const newChatsById = new Map(state.chatsById)
      newChatsById.delete(chatId)
      // Deleting an id cannot change the relative order of the survivors.
      return { chatsById: newChatsById, chatIds: state.chatIds.filter(id => id !== chatId) }
    }),
}))

// Selector hook to get a single chat by ID - only re-renders when that specific chat changes
export const useChatById = (chatId: string) => {
  return useChatStore(useCallback((state: ChatStore) => state.chatsById.get(chatId), [chatId]))
}

// Selector hook to get only chat IDs (for list rendering) - doesn't re-render on chat content changes
export const useChatIds = () => {
  return useChatStore(useShallow((state: ChatStore) => state.chatIds))
}

// Selector for filtered chat IDs based on search and archive view.
export const useFilteredChatIds = (showArchived = false) => {
  return useChatStore(
    useShallow((state: ChatStore) => {
      const { chatIds, chatsById, searchTerm } = state
      const term = searchTerm.toLowerCase()

      return chatIds.filter(id => {
        const chat = chatsById.get(id)
        if (!chat) return false
        if (!!chat.archived !== showArchived) return false
        return !term || chat.name.toLowerCase().includes(term)
      })
    }),
  )
}

// Number of archived chats, for the "Archived" entry row.
export const useArchivedCount = () => {
  return useChatStore((state: ChatStore) => {
    let n = 0
    for (const chat of state.chatsById.values()) if (chat.archived) n++
    return n
  })
}

// Legacy helper to get chats as array (for backward compatibility)
export const useChatsArray = () => {
  return useChatStore(
    useShallow((state: ChatStore) => {
      return state.chatIds.map(id => state.chatsById.get(id)!).filter(Boolean)
    }),
  )
}
