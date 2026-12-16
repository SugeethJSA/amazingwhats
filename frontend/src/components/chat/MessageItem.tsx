import React, { useState, useEffect, useMemo, useRef, lazy, Suspense } from "react"
import { create } from "zustand"
import {
  DownloadMediaToFile,
  EditMessage,
  GetCachedAvatar,
  GetPollVotes,
  RevokeMessage,
  DeleteForMe,
  SendReaction,
  NewsletterSendReaction,
  SetMessagePinned,
  AcceptGroupInviteLink,
  StarMessage,
} from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import { MediaContent } from "./MediaContent"
import { DownloadProgress } from "./DownloadProgress"
import { QuotedMessage } from "./QuotedMessage"
import { ReactionBubble, ReactionDetails } from "./Reactions"
import { ReaderDetails } from "./ReaderDetails"
import { LinkPreview } from "./LinkPreview"
import clsx from "clsx"
import ConfirmDialog from "@/components/common/ConfirmDialog"
import { MessageMenu } from "./MessageMenu"
import { ForwardDialog } from "./ForwardDialog"
import { PollVoteDialog } from "./PollVoteDialog"
import {
  ClockPendingIcon,
  SingleTickIcon,
  DoubleTickIcon,
  ReadTickIcon,
  ForwardedIcon,
  DownloadIcon,
  UserAvatar,
} from "../../assets/svgs/chat_icons"
import { useContactStore } from "../../store/useContactStore"
import { useDownloadProgressStore } from "../../store/useDownloadProgressStore"
import { useChatStore, useMessageStore, useUIStore } from "../../store"
import type { Message } from "../../store/types"
import type { PollVotesResult } from "../../../bindings/github.com/lugvitc/amazingwhats/api/models.js"
import { isMe } from "../../lib/self"
import {
  formatPhone,
  phoneFromJID,
  htmlToPlainText,
  sanitizeHtml,
  highlightMentions,
} from "../../lib/utils"
import { LRUCache } from "../../lib/lruCache"
import type { ContactActionTarget } from "../../hooks/useContactActions"

const QUICK_REACTIONS = ["👍", "❤️", "😂", "😮", "😢", "🙏"]
const EmojiPicker = lazy(() => import("./EmojiPickerLazy"))

// One keyboard-focus treatment for this file, driven by the shared
// --color-focus-ring token from style.css (never a component-local green).
const FOCUS_RING =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--color-focus-ring)"

// whatsmeow receipt types arrive as strings on message.receiptStatus. One
// resolver drives both the drawn glyph and the accessible label, so the two
// can never disagree about which state the message is in.
//
// Self-categories ("read-self", "played-self", ...) are our own other device
// syncing, never a peer reading. useMessageStore.applyReceipt drops them for
// the same reason; they are kept in their own set so they can never paint blue.
const READ_RECEIPTS = new Set(["read", "reads", "played"])
const SELF_RECEIPTS = new Set(["read-self", "read_self", "played-self", "played_self"])
const DELIVERED_RECEIPTS = new Set(["delivered", "delivery", "received"])

/** A receipt that proves a *peer* read the message (never our own device). */
const isPeerRead = (status: string) =>
  READ_RECEIPTS.has(status) && !SELF_RECEIPTS.has(status)

type ReceiptState = "sending" | "sent" | "delivered" | "read"

// Phone-number part of a JID, ignoring device and server suffixes. Lossy by
// design: only the member-role fallback uses it, and only behind a length guard.
const jidKey = (jid: string) => (jid || "").split("@")[0].split(":")[0]

// Canonical identity for receipt matching: lowercased user@server with the
// device suffix dropped. The server is kept on purpose: a LID ("1234@lid") and
// a phone JID ("1234@s.whatsapp.net") can share digits while being different
// people, so conflating them would paint false blue ticks.
const canonicalJid = (jid: string): string => {
  const raw = (jid || "").trim().toLowerCase()
  if (!raw) return ""
  const at = raw.indexOf("@")
  const user = (at < 0 ? raw : raw.slice(0, at)).split(":")[0]
  if (!user) return ""
  const server = at < 0 ? "" : raw.slice(at + 1)
  return server ? `${user}@${server}` : user
}

/** A role we can prove from GetGroupInfo — never inferred or fabricated. */
export type MemberRole = "owner" | "admin"
export type MemberRoleIndex = Record<string, MemberRole>

// Digits alone are lossy: a short or truncated phone value can collide with an
// unrelated identity. Only a full-length user part may produce a digits key,
// and exact JID keys are always preferred when resolving a sender.
const MIN_ROLE_DIGITS = 8

/** Exact, normalised JID key. Non-JID values (e.g. a formatted phone) yield none. */
export function jidRoleKey(value: string | undefined | null): string | null {
  const raw = (value || "").trim().toLowerCase()
  const at = raw.indexOf("@")
  if (at <= 0 || at === raw.length - 1) return null
  const user = raw.slice(0, at).split(":")[0]
  const server = raw.slice(at + 1)
  if (!user || !server) return null
  return `jid:${user}@${server}`
}

/** Digits fallback key, only for a long enough identity (never a short phno). */
export function digitRoleKey(value: string | undefined | null): string | null {
  const digits = jidKey(value || "").replace(/\D/g, "")
  if (digits.length < MIN_ROLE_DIGITS) return null
  return `digits:${digits}`
}

/** Every defensible key one roster identity can contribute to the index. */
export function roleKeysFor(value: string | undefined | null): string[] {
  const keys: string[] = []
  const exact = jidRoleKey(value)
  if (exact) keys.push(exact)
  const digits = digitRoleKey(value)
  if (digits) keys.push(digits)
  return keys
}

/**
 * Frontend-only member-role cache, keyed by chat id. It lives outside the chat
 * store because a chat-list refresh rebuilds ChatItem objects and would drop
 * the roles mid-conversation. Only ChatDetail writes it, from GetGroupInfo.
 */
interface MemberRoleStore {
  rolesByChat: Record<string, MemberRoleIndex>
  setRoles: (chatId: string, roles: MemberRoleIndex) => void
}
export const useMemberRoleStore = create<MemberRoleStore>(set => ({
  rolesByChat: {},
  setRoles: (chatId, roles) =>
    set(state => ({ rolesByChat: { ...state.rolesByChat, [chatId]: roles } })),
}))

/**
 * Tick state is derived from real per-reader data, never from a single volatile
 * status string. In a group we only paint blue once *every* known peer has a
 * read receipt; without a roster we stay double-gray rather than claim an
 * "all read" we cannot prove.
 *
 * Known limitation: WhatsApp addresses one person as a phone JID (PN) or a LID,
 * and the frontend has no LID<->PN mapping (group metadata on the backend
 * does). Matching is exact canonical form only, so when the roster and the
 * reader use different forms for one person ticks stay gray instead of
 * guessing from digits. A backend-provided mapping would remove this.
 */
function receiptState(message: Message, chatId: string, participantJIDs?: string[]): ReceiptState {
  if (message.isPending) return "sending"
  const status = (message.receiptStatus ?? "").toLowerCase()
  // Our own other-device sync proves nothing about a peer reading it.
  const peerRead = isPeerRead(status)
  const readBy = (message.readBy ?? []).filter(jid => !!jid && !isMe(jid))
  const delivered = DELIVERED_RECEIPTS.has(status) || (message.deliveredTo?.length ?? 0) > 0

  if (chatId.endsWith("@g.us")) {
    // Dedupe by canonical identity: the roster repeating one person (casing,
    // device suffix) must not make "everyone read" unsatisfiable.
    const peers = Array.from(
      new Set(
        (participantJIDs ?? [])
          .filter(jid => !!jid && !isMe(jid))
          .map(canonicalJid)
          .filter(Boolean),
      ),
    )
    if (peers.length === 0 || readBy.length === 0) {
      // No roster or no receipts: gray double tick, never a guessed blue.
      return peerRead || delivered ? "delivered" : "sent"
    }
    const readers = new Set(readBy.map(canonicalJid))
    return peers.every(peer => readers.has(peer)) ? "read" : "delivered"
  }

  // 1:1: the peer's read receipt is the only thing that turns ticks blue.
  if (readBy.length > 0) return "read"
  if (peerRead) return "read"
  return delivered ? "delivered" : "sent"
}

const RECEIPT_LABELS: Record<ReceiptState, string> = {
  sending: "Sending",
  sent: "Sent",
  delivered: "Delivered",
  read: "Read",
}

// Sending, Sent, Delivered and Read each get their own artwork. Colour comes
// from the wrapper's currentColor, so one glyph set serves light and dark.
const RECEIPT_ICONS: Record<ReceiptState, React.FC> = {
  sending: ClockPendingIcon,
  sent: SingleTickIcon,
  delivered: DoubleTickIcon,
  read: ReadTickIcon,
}

type NotificationOptions = {
  tone?: "info" | "success" | "error" | "warning"
  action?: { label: string; onClick: () => void }
  durationMs?: number
}
// The UI store owns the toast contract; this cast keeps the file type-safe
// against the shared signature while the store's options overload lands.
type Notify = (message: string, options?: NotificationOptions) => number

const votedPollKeys = new Set<string>()

interface MessageItemProps {
  message: Message
  chatId: string
  firstInGroup?: boolean
  pinnedIds?: Set<string>
  sentMediaCache: React.MutableRefObject<Map<string, string>>
  onReply?: (message: Message) => void
  onQuotedClick?: (messageId: string) => void
  onContactAction?: (target: ContactActionTarget, anchor?: HTMLElement | null) => void
  highlightedMessageId?: string | null
  isAnnounceGroup?: boolean
}

// Module-level cache: one avatar lookup per sender per session, shared by
// every message row (Virtuoso mounts/unmounts rows constantly).
const senderAvatarCache = new LRUCache<string, string | null>(128, 16 * 1024 * 1024, value =>
  value ? value.length : 1,
)

function SenderAvatar({
  jid,
  name,
  onOpen,
}: {
  jid: string
  name: string
  onOpen?: (anchor: HTMLElement) => void
}) {
  const [url, setUrl] = useState<string | null>(senderAvatarCache.get(jid) ?? null)

  useEffect(() => {
    if (!jid || senderAvatarCache.has(jid)) return
    let live = true
    GetCachedAvatar(jid, false)
      .then(u => {
        senderAvatarCache.set(jid, u || null)
        if (live) setUrl(u || null)
      })
      .catch(() => senderAvatarCache.set(jid, null))
    return () => {
      live = false
    }
  }, [jid])

  return (
    <button
      type="button"
      onClick={event => onOpen?.(event.currentTarget)}
      aria-label={`Contact actions for ${name}`}
      className="w-7 h-7 ml-3 rounded-full overflow-hidden bg-light-tertiary dark:bg-gray-600 shrink-0 self-start flex items-center justify-center text-light-muted dark:text-dark-muted [&_svg]:w-5 [&_svg]:h-5"
    >
      {url ? (
        <img
          src={url}
          alt=""
          className="w-full h-full object-cover"
          loading="lazy"
          decoding="async"
        />
      ) : (
        <UserAvatar />
      )}
    </button>
  )
}

/**
 * Small role badge shown next to a group sender's name. Only rendered when
 * ChatDetail resolved a real group_owner / is_admin entry for that identity;
 * sr-only text gives assistive tech the same context as the visible label.
 */
function MemberRoleTag({ role }: { role: MemberRole }) {
  const label = role === "owner" ? "Owner" : "Admin"
  return (
    <span
      className="shrink-0 rounded-full bg-green-muted px-1.5 py-0.5 text-[10px] font-semibold leading-none text-green-ink dark:bg-green-900/30 dark:text-green-tint"
      title={`Group ${label.toLowerCase()}`}
    >
      <span className="sr-only">Group role: </span>
      {label}
    </span>
  )
}

/**
 * Inline progress for one message. Kept as its own tiny component so a byte
 * event updates only this node, not the whole (expensive) message row. The
 * boolean is a stable primitive selector: for every other message it stays
 * `false`, so no bars are rendered and no rows re-render.
 */
function InlineDownloadProgress({ messageId }: { messageId: string }) {
  const isDownloading = useDownloadProgressStore(
    state => state.entries[messageId]?.phase === "downloading",
  )
  const downloaded = useDownloadProgressStore(state => state.entries[messageId]?.downloaded ?? -1)
  const total = useDownloadProgressStore(state => state.entries[messageId]?.total ?? -1)
  const percent = useDownloadProgressStore(state => state.entries[messageId]?.percent ?? -1)
  if (!isDownloading) return null

  return (
    <div className="mt-1.5">
      <DownloadProgress downloaded={downloaded} total={total} percent={percent} compact />
    </div>
  )
}

// Detect emoji-only messages so they render large without a visible change
// in bubble chrome, like WhatsApp.
const EMOJI_ONLY_RE = /^[\p{Extended_Pictographic}\p{Emoji_Component}\u{FE0F}\u{200D}\s]+$/u

const formatSize = (bytes: number) => {
  if (!bytes) return "0 B"
  const k = 1024
  const sizes = ["B", "KB", "MB", "GB"]
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + " " + sizes[i]
}

export function MessageItem({
  message,
  chatId,
  firstInGroup = true,
  pinnedIds,
  sentMediaCache,
  onReply,
  onQuotedClick,
  onContactAction,
  highlightedMessageId,
  isAnnounceGroup = false,
}: MessageItemProps) {
  const isFromMe = message.Info.IsFromMe
  // Optimistic bubbles only exist in the frontend until wa:new_message
  // reconciles them to a real WhatsApp ID. Their local payload is the source
  // of truth while pending, so never send the temp ID to the backend.
  const isPending = !!message.isPending
  const content = message.Content
  const isSticker = !!content?.stickerMessage
  const mediaBody =
    content?.imageMessage ||
    content?.videoMessage ||
    content?.audioMessage ||
    content?.stickerMessage ||
    undefined
  const isGroup = chatId.endsWith("@g.us")
  // Empty for @lid senders — those JIDs carry no phone number.
  const senderPhone = formatPhone(phoneFromJID(message.Info.Sender))
  // Seed sender name/color from the cache synchronously so a cached group
  // message renders correctly on first paint and never re-renders for it.
  const cachedSender =
    !isFromMe && isGroup && message.Info.Sender
      ? useContactStore.getState().contacts[message.Info.Sender]
      : undefined
  const [senderName, setSenderName] = useState(
    cachedSender?.name || "~ " + message.Info.PushName || "Unknown",
  )
  const [senderColor, setSenderColor] = useState<string | undefined>(cachedSender?.senderColor)
  // One target builder for the sender avatar and both sender-name positions.
  // The hook resolves LIDs and looks up admin rights before rendering actions.
  const openSenderActions = (anchor: HTMLElement) => {
    onContactAction?.(
      {
        jid: message.Info.Sender,
        displayName: senderName.replace(/^~\s*/, "").trim() || "Contact",
        phone: senderPhone || phoneFromJID(message.Info.Sender) || undefined,
        groupJid: isGroup ? chatId : undefined,
      },
      anchor,
    )
  }
  const getSenderInfo = useContactStore(state => state.getSenderInfo)
  const addReactionToMessage = useMessageStore(state => state.addReactionToMessage)
  const notify = useUIStore(s => s.addNotification) as unknown as Notify
  const [showReactionPicker, setShowReactionPicker] = useState(false)
  const [showFullEmoji, setShowFullEmoji] = useState(false)
  const [showReactionDetails, setShowReactionDetails] = useState(false)
  const reactionPillRef = useRef<HTMLButtonElement>(null)
  // Group roster from the chat store; only used to decide "everyone read".
  const participantJIDs = useChatStore(state => state.chatsById.get(chatId)?.participantJIDs)
  // Role index from the same GetGroupInfo call (exact JIDs + long-digit keys).
  const participantRoles = useMemberRoleStore(state => state.rolesByChat[chatId])
  // Prefer an exact canonical JID match (PN or action_jid/LID). Only then try
  // the lossy digits fallback, which requires a full-length identity. An
  // unknown or ambiguous sender stays untagged.
  const senderRole = (() => {
    if (!isGroup || isFromMe || !participantRoles) return undefined
    const exact = jidRoleKey(message.Info.Sender)
    if (exact) {
      const role = participantRoles[exact]
      if (role === "owner" || role === "admin") return role
    }
    for (const value of [message.Info.Sender, senderPhone]) {
      const key = digitRoleKey(value)
      const role = key ? participantRoles[key] : undefined
      if (role === "owner" || role === "admin") return role
    }
    return undefined
  })()
  const [showReaderDetails, setShowReaderDetails] = useState(false)
  const receiptAnchorRef = useRef<HTMLButtonElement>(null)
  // Derived directly from the message; no state/effect needed (a state+effect
  // here forced an extra re-render per message on mount).
  const reactions = message.reactions ?? []

  // Helper function to render caption with markdown
  const renderCaption = (caption: string | undefined) => {
    if (!caption) return null
    return (
      <div
        className="mt-1"
        dangerouslySetInnerHTML={{ __html: highlightMentions(sanitizeHtml(caption)) }}
      />
    )
  }

  const handleMediaDownload = async () => {
    if (isPending) return
    try {
      await DownloadMediaToFile(message.Info.ID)
    } catch (e) {
      console.error("Failed to download media", e)
    }
  }

  const handleReply = () => onReply?.(message)

  const handleCopy = () => {
    const textToCopy = content?.conversation || content?.extendedTextMessage?.text || ""
    if (textToCopy) {
      navigator.clipboard.writeText(htmlToPlainText(textToCopy))
    }
  }

  const handleReact = () => setShowReactionPicker(v => !v)

  const myReaction = reactions.find(r => isMe(r.sender_id))?.emoji

  const sendReaction = (emoji: string) => {
    if (isPending) return
    const finalEmoji = myReaction === emoji ? "" : emoji
    if (chatId.endsWith("@newsletter")) {
      const serverID = parseInt(message.Info.ID, 10) || 0
      NewsletterSendReaction(chatId, serverID, finalEmoji).catch(() => {})
    } else {
      const senderJID = isFromMe ? "" : message.Info.Sender
      SendReaction(chatId, senderJID, message.Info.ID, finalEmoji).catch(() => {})
    }
    addReactionToMessage(chatId, message.Info.ID, finalEmoji, "me")
    setShowReactionPicker(false)
    setShowFullEmoji(false)
  }

  const isPinned = pinnedIds?.has(message.Info.ID) ?? false

  const handlePin = () => {
    if (isPending) return
    SetMessagePinned(chatId, message.Info.Sender, message.Info.ID, isFromMe, !isPinned).catch(err =>
      console.error("Failed to toggle message pin:", err),
    )
  }

  const [editing, setEditing] = useState(false)
  const [editText, setEditText] = useState("")

  const handleEdit = () => {
    if (isPending) return
    const text = content?.conversation || content?.extendedTextMessage?.text || ""
    setEditText(htmlToPlainText(text))
    setEditing(true)
  }

  // Ctrl+ArrowUp ("Edit last message") dispatches a window event naming the
  // target message; the matching MessageItem switches itself into edit mode.
  useEffect(() => {
    const onEditRequest = (e: Event) => {
      const targetId = (e as CustomEvent<string>).detail
      if (!isFromMe || targetId !== message.Info?.ID) return
      const text = content?.conversation || content?.extendedTextMessage?.text || ""
      if (!text || text.startsWith("[system]")) return
      handleEdit()
    }
    window.addEventListener("wa:edit-message", onEditRequest)
    return () => window.removeEventListener("wa:edit-message", onEditRequest)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isFromMe, message.Info?.ID, content])

  const handleEditSubmit = async () => {
    if (isPending) return
    const cleanText = htmlToPlainText(editText)
    if (!cleanText.trim()) return
    try {
      await EditMessage(chatId, message.Info.ID, cleanText)
      setEditing(false)
    } catch (e) {
      console.error("EditMessage failed:", e)
    }
  }

  // Deletion is irreversible in both directions: there is no revoke-undo or
  // local-restore binding. The confirmation names that consequence plainly,
  // so no undo action is offered after success.
  const [pendingDelete, setPendingDelete] = useState(false)
  const deleteBusyRef = useRef(false)

  const handleDelete = () => {
    if (!isPending) setPendingDelete(true)
  }

  const confirmDelete = async () => {
    if (isPending || deleteBusyRef.current) return
    deleteBusyRef.current = true
    setPendingDelete(false)
    const method = isFromMe ? RevokeMessage : DeleteForMe
    try {
      await method(chatId, message.Info.ID)
      notify(isFromMe ? "Message deleted for everyone" : "Message removed from this device", {
        tone: "success",
        durationMs: 5000,
      })
    } catch {
      // Never surface the backend's raw error (it may contain JIDs or paths).
      notify(
        isFromMe
          ? "Couldn't delete the message for everyone. Please try again."
          : "Couldn't remove the message from this device. Please try again.",
        { tone: "error", durationMs: 6000 },
      )
    } finally {
      deleteBusyRef.current = false
    }
  }

  const handleStar = () => {
    if (isPending) return
    StarMessage(chatId, message.Info.ID, true).catch((e: any) =>
      console.error("Star message failed:", e),
    )
  }

  const [forwardTarget, setForwardTarget] = useState<string | null>(null)
  const handleForward = () => {
    if (!isPending) setForwardTarget(message.Info.ID)
  }
  const [pollVoteOpen, setPollVoteOpen] = useState(false)

  // Restore the "Voted ✓" state for poll cards across restarts: the backend
  // stores votes in messages.db, so ask it once per poll message. The
  // in-memory Set above still provides instant feedback while the RPC is in
  // flight. Counts are also kept here so poll cards created before vote
  // tracking existed can show tallies even though their stored HTML predates
  // the results block.
  const isPollCard =
    content?.conversation?.includes('class="msg-poll"') ||
    content?.extendedTextMessage?.text?.includes('class="msg-poll"') ||
    false
  const [pollVotes, setPollVotes] = useState<PollVotesResult | null>(null)
  useEffect(() => {
    if (isPending || !isPollCard || !message?.Info?.ID || !chatId) return
    let live = true
    GetPollVotes(chatId, message.Info.ID)
      .then(res => {
        if (!live || !res) return
        setPollVotes(res)
        if (res.hasVoted) votedPollKeys.add(message.Info.ID)
      })
      .catch(() => {})
    return () => {
      live = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chatId, message?.Info?.ID, isPollCard])

  const INVITE_LINK_RE = /chat\.whatsapp\.com\/([A-Za-z0-9_-]+)/
  const [joinBusy, setJoinBusy] = useState(false)
  const [joinError, setJoinError] = useState("")
  const [joinSuccess, setJoinSuccess] = useState("")
  const textContent = content?.conversation || content?.extendedTextMessage?.text || ""
  const inviteMatch = textContent.match(INVITE_LINK_RE)
  const hasInviteLink = !!inviteMatch

  const handleAcceptInvite = async () => {
    if (!inviteMatch) return
    setJoinBusy(true)
    setJoinError("")
    setJoinSuccess("")
    try {
      await AcceptGroupInviteLink(inviteMatch[1])
      setJoinSuccess("Joined group!")
    } catch (e: any) {
      setJoinError(e?.message || "Failed to join")
    } finally {
      setJoinBusy(false)
    }
  }

  // Fetch group member name + color from the cached store (one RPC per sender,
  // then synchronous) so scrolling a group chat doesn't fire an RPC per row.
  useEffect(() => {
    if (isFromMe || !isGroup || !message.Info.Sender) return
    // Already seeded from cache above — no fetch, no re-render.
    if (useContactStore.getState().contacts[message.Info.Sender]) return
    let cancelled = false
    getSenderInfo(message.Info.Sender)
      .then(({ name, color }) => {
        if (cancelled) return
        if (name) setSenderName(name)
        if (color) setSenderColor(color)
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [message.Info.Sender, isGroup, isFromMe, getSenderInfo])

  const contextInfo =
    content?.extendedTextMessage?.contextInfo ||
    content?.imageMessage?.contextInfo ||
    content?.videoMessage?.contextInfo ||
    content?.audioMessage?.contextInfo ||
    content?.documentMessage?.contextInfo ||
    content?.stickerMessage?.contextInfo

  const isTextContent = !!(content?.conversation || content?.extendedTextMessage?.text)

  // Intl formatting is relatively expensive — compute once per timestamp.
  const timeStr = useMemo(
    () =>
      new Date(message.Info.Timestamp).toLocaleTimeString([], {
        hour: "numeric",
        minute: "2-digit",
      }),
    [message.Info.Timestamp],
  )

  // Inline metadata (time + receipt glyph). For text messages it floats into
  // the last line WhatsApp-style; for media/documents it renders as a bottom
  // row. The glyph and its label share one receipt state.
  const timeMeta = (floated: boolean) => {
    const state = receiptState(message, chatId, participantJIDs)
    const receiptText =
      state === "read"
        ? (() => {
            // Resolved contact names only — a raw JID is never display text.
            const names = (message.readBy ?? [])
              .map(jid => useContactStore.getState().contacts[jid]?.name)
              .filter((name): name is string => !!name)
            return names.length ? `Read by ${names.join(", ")}` : "Read by"
          })()
        : `Message ${RECEIPT_LABELS[state].toLowerCase()}`
    const ReceiptGlyph = RECEIPT_ICONS[state]
    return (
      <span
        className={clsx(
          "inline-flex items-center gap-1 text-[11px] leading-none opacity-75 select-none whitespace-nowrap",
          floated && "float-right ml-2 mt-2",
        )}
      >
        {message.edited && <span className="italic">Edited</span>}
        <span>{timeStr}</span>
        {isFromMe && (
          <button
            ref={receiptAnchorRef}
            type="button"
            disabled={isPending}
            aria-label={receiptText}
            title={receiptText}
            onClick={() => {
              setShowReactionDetails(false)
              setShowReactionPicker(false)
              setShowFullEmoji(false)
              setShowReaderDetails(true)
            }}
            className={clsx(
              "inline-flex items-center rounded-sm transition-colors duration-300 disabled:cursor-default",
              state === "read" ? "text-tick-read" : "text-tick-muted",
              FOCUS_RING,
            )}
          >
            <ReceiptGlyph />
          </button>
        )}
      </span>
    )
  }

  const renderContent = () => {
    if (!content) return <span className="italic opacity-70">Empty Message</span>
    else if (content.conversation || content.extendedTextMessage?.text) {
      const htmlContent = content.conversation || content.extendedTextMessage?.text || ""
      const stripped = htmlContent
        .replace(/<[^>]*>/g, "")
        .replace(/&\w+;/g, "")
        .trim()
      const emojiOnly = stripped.length > 0 && stripped.length <= 16 && EMOJI_ONLY_RE.test(stripped)
      return (
        <>
          {editing ? (
            <div className="flex gap-2">
              <input
                value={editText}
                onChange={e => setEditText(e.target.value)}
                onKeyDown={e => e.key === "Enter" && handleEditSubmit()}
                className={`flex-1 bg-transparent border border-light-border dark:border-gray-600 rounded px-2 py-1 text-sm ${FOCUS_RING}`}
                autoFocus
              />
              <button
                onClick={handleEditSubmit}
                className="text-xs text-link-ink dark:text-green-ink font-medium"
              >
                Save
              </button>
              <button
                onClick={() => setEditing(false)}
                className="text-xs text-light-muted dark:text-dark-muted"
              >
                Cancel
              </button>
            </div>
          ) : (
            <div className={clsx("[display:flow-root]", emojiOnly && "text-[32px] leading-10")}>
              <span
                dangerouslySetInnerHTML={{ __html: highlightMentions(sanitizeHtml(htmlContent)) }}
              />
              {timeMeta(true)}
            </div>
          )}
          {hasInviteLink && (
            <div className="mt-2 flex flex-col gap-1">
              <button
                onClick={handleAcceptInvite}
                disabled={joinBusy || !!joinSuccess}
                className="w-full rounded-lg bg-green px-3 py-1.5 text-sm font-medium text-action-ink hover:bg-green-hover disabled:opacity-50 transition-colors"
              >
                {joinBusy ? "Joining..." : joinSuccess ? "Joined ✓" : "Accept Invite"}
              </button>
              {joinError && <span className="text-xs text-danger-ink">{joinError}</span>}
            </div>
          )}
          {htmlContent.includes('class="msg-poll"') && (
            <>
              {pollVotes && pollVotes.totalVotes > 0 && !htmlContent.includes("poll-results") && (
                <div className="mt-2 w-full space-y-1">
                  {pollVotes.options.map((opt, i) => {
                    const pct = Math.round((opt.votes / pollVotes.totalVotes) * 100)
                    const mine = pollVotes.myVoteIndices.includes(i)
                    return (
                      <div
                        key={opt.name}
                        className="flex items-center justify-between gap-2 rounded-lg px-3 py-1.5 text-sm bg-black/5 dark:bg-white/5"
                      >
                        <span className="truncate">
                          {mine && <span className="text-green-ink dark:text-green-400">✓ </span>}
                          {opt.name}
                        </span>
                        <span className="shrink-0 opacity-75">
                          {opt.votes} · {pct}%
                        </span>
                      </div>
                    )
                  })}
                  <div className="text-xs opacity-75">
                    {pollVotes.totalVotes} vote{pollVotes.totalVotes === 1 ? "" : "s"}
                  </div>
                </div>
              )}
              {votedPollKeys.has(message.Info.ID) || htmlContent.includes("poll-mine") ? (
                <div className="mt-2 w-full rounded-lg border border-green-500/30 bg-green-500/5 px-3 py-1.5 text-sm text-green-ink dark:text-green-400 text-center">
                  Voted ✓
                </div>
              ) : (
                <button
                  onClick={() => setPollVoteOpen(true)}
                  className="mt-2 w-full rounded-lg border border-green bg-green/10 px-3 py-1.5 text-sm font-medium text-green-ink hover:bg-green/20 transition-colors"
                >
                  Vote
                </button>
              )}
              {pollVoteOpen && (
                <PollVoteDialog
                  chatId={chatId}
                  messageId={message.Info.ID}
                  question={htmlContent
                    .replace(/<[^>]*>/g, "")
                    .replace(/📊\s*/, "")
                    .split("○")[0]
                    .trim()}
                  options={
                    htmlContent
                      .match(/○\s*([^<]+)/g)
                      ?.map((o: string) => o.replace(/○\s*/, "").trim()) || []
                  }
                  onClose={() => setPollVoteOpen(false)}
                  onVote={() => votedPollKeys.add(message.Info.ID)}
                />
              )}
            </>
          )}
          {htmlContent.includes('class="msg-link"') && (
            <LinkPreview messageId={message.Info.ID} preview={message.link_preview ?? null} />
          )}
        </>
      )
    } else if (content.imageMessage)
      return (
        <div className="flex flex-col">
          <MediaContent
            message={message}
            type="image"
            chatId={chatId}
            sentMediaCache={sentMediaCache}
            onDownload={handleMediaDownload}
          />
          {renderCaption(content.imageMessage.caption)}
        </div>
      )
    else if (content.videoMessage)
      return (
        <div className="flex flex-col">
          <MediaContent
            message={message}
            type="video"
            chatId={chatId}
            isGif={!!content.videoMessage.gifPlayback}
            sentMediaCache={sentMediaCache}
            onDownload={handleMediaDownload}
          />
          {renderCaption(content.videoMessage.caption)}
        </div>
      )
    else if (content.audioMessage)
      return (
        <MediaContent
          message={message}
          type="audio"
          chatId={chatId}
          sentMediaCache={sentMediaCache}
        />
      )
    else if (content.stickerMessage)
      return <MediaContent message={message} type="sticker" chatId={chatId} />
    else if (content.documentMessage) {
      const doc = content.documentMessage
      const fileName = doc.fileName || "Document"
      const extension = fileName.split(".").pop()?.toUpperCase() || "FILE"
      // fileLength is not available in DecodedMessageContent, show "Unknown size"
      const fileSize = 0

      return (
        <div className="flex flex-col">
          <div className="flex items-center gap-3 bg-black/5 dark:bg-white/5 p-2 rounded-lg min-w-60">
            <div className="w-10 h-12 bg-danger rounded flex items-center justify-center text-white font-bold text-[10px] relative">
              <div className="absolute top-0 right-0 border-t-10 border-r-10 border-t-white/20 border-r-transparent"></div>
              {extension.slice(0, 4)}
            </div>
            <div className="flex-1 min-w-0 text-left">
              <div className="truncate font-medium text-sm text-light-text dark:text-gray-100">
                {fileName}
              </div>
              <div className="text-xs opacity-75 text-light-muted dark:text-dark-muted">
                {fileSize > 0 ? formatSize(fileSize) : "Document"}
              </div>
            </div>
            <button
              onClick={handleMediaDownload}
              title="Download Document"
              aria-label="Download document"
              className={`p-2 border border-light-border dark:border-gray-600 rounded-full ${FOCUS_RING}`}
            >
              <span aria-hidden="true">
                <DownloadIcon />
              </span>
            </button>
          </div>
          {renderCaption(doc.caption)}
        </div>
      )
    }
    // Note: senderKeyDistributionMessage and reactionMessage are not stored in messages.db
    // Reactions are stored separately and shown via the Reactions field
    return <span className="italic opacity-70 text-xs">Unsupported Message Type</span>
  }

  const hasMedia = !!(content?.imageMessage || content?.videoMessage)

  const isSystemMsg = !!(textContent && textContent.startsWith("[system]"))
  const isCallLog = !!(textContent && textContent.startsWith("[call]"))

  // System messages render as centered indicator lines (no bubble).
  if (isSystemMsg) {
    const displayText = textContent.replace(/^\[system\]/, "").trim()
    return (
      <div className="flex justify-center my-1.5">
        <span className="text-xs text-light-muted dark:text-gray-400 italic text-center max-w-md select-none">
          {displayText}
        </span>
      </div>
    )
  }

  // Call log entries render as centered call history cards.
  if (isCallLog) {
    const raw = textContent.replace(/^\[call\]/, "").trim()
    // Format: 📞[status] [mediaType] call[ · duration]
    const body = raw.replace(/^(📞|📹)/, "").trim()
    const isMissed = body.startsWith("missed")
    const durMatch = body.match(/·\s*(\d+:\d+)/)
    const duration = durMatch ? durMatch[1] : ""
    const isVideo = body.includes("video")

    return (
      <div className="flex justify-center my-1">
        <div className="flex items-center gap-2 rounded-lg px-3 py-1.5 text-xs select-none bg-black/20 dark:bg-white/5 border border-white/5">
          <span className="text-base">{isVideo ? "📹" : "📞"}</span>
          <span className="text-gray-300 font-medium">{isVideo ? "Video Call" : "Voice Call"}</span>
          {duration && <span className="text-gray-500 font-mono">{duration}</span>}
          {isMissed && <span className="text-red-400 font-medium">Missed</span>}
        </div>
      </div>
    )
  }

  return (
    <>
      <div
        className={clsx(
          "flex group",
          isAnnounceGroup ? "justify-center" : isFromMe ? "justify-end" : "justify-start",
          // Reserve room for the reaction pill overhanging the bubble bottom.
          reactions.length > 0 && "mb-3",
          {
            // Transition scoped to the highlighted row only — a blanket
            // transition on every row makes scrolling more expensive.
            "bg-green/50 dark:bg-green/40 transition-colors duration-200":
              highlightedMessageId === message.Info.ID,
          },
        )}
      >
        {/* Sender avatar column (group chats, received): avatar on the first
            message of a run, an equally wide spacer on the rest.
            Hidden in announcement groups — all messages are centered. */}
        {!isAnnounceGroup &&
          !isFromMe &&
          isGroup &&
          (firstInGroup ? (
            <SenderAvatar jid={message.Info.Sender} name={senderName} onOpen={openSenderActions} />
          ) : (
            <div className="w-7 ml-3 shrink-0" />
          ))}
        <div
          className={clsx(
            "max-w-[85%] lg:max-w-[65%] rounded-2xl px-3 pt-1.5 pb-2 relative min-w-0 shadow-sm",
            isAnnounceGroup ? "mx-auto" : !isFromMe && isGroup ? "ml-2 mr-5" : "mx-5",
            {
              "w-min": hasMedia,
              "bg-transparent shadow-none": isSticker,
              "rounded-tl-md": firstInGroup && !isFromMe && !isSticker,
              "rounded-tr-md": firstInGroup && isFromMe && !isSticker,

              // Announcement group — neutral bubble for all messages
              "bg-light-secondary dark:bg-gray-800 text-light-text dark:text-gray-100":
                isAnnounceGroup && !isSticker,

              // SENT
              "bg-sent-bubble-bg dark:bg-sent-bubble-dark-bg text-(--color-sent-bubble-text) dark:text-(--color-sent-bubble-dark-text)":
                isFromMe && !isSticker && !isAnnounceGroup,

              // RECEIVED
              "bg-received-bubble-bg dark:bg-received-bubble-dark-bg text-(--color-received-bubble-text) dark:text-(--color-received-bubble-dark-text)":
                !isFromMe && !isSticker && !isAnnounceGroup,
            },
          )}
        >
          {/* Sender name — always shown in announcement groups (centered has
              no left-side context), otherwise only for received group messages. */}
          {isAnnounceGroup && (
            <div className="flex items-baseline justify-center gap-4 mb-0.5 pt-0.5">
              <span className="flex min-w-0 items-baseline gap-1">
                <button
                  type="button"
                  onClick={event => openSenderActions(event.currentTarget)}
                  aria-label={`Contact actions for ${senderName}`}
                  className="max-w-full truncate text-left text-[11px] font-semibold hover:underline underline-offset-2"
                  style={{ color: senderColor }}
                >
                  {senderName}
                </button>
                {senderRole && <MemberRoleTag role={senderRole} />}
              </span>
              {senderName.startsWith("~") && senderPhone && (
                <span className="shrink-0 text-[11px] text-black/70 dark:text-white/70">
                  {senderPhone}
                </span>
              )}
            </div>
          )}

          {/* Hover reaction trigger just outside the bubble (WhatsApp-style).
              This is the quick-picker control; the reaction pill below opens
              the "who reacted" details instead. */}
          <button
            type="button"
            onClick={() => {
              setShowReactionDetails(false)
              setShowReaderDetails(false)
              setShowReactionPicker(v => !v)
            }}
            aria-label="React to message"
            aria-expanded={showReactionPicker}
            title="React"
            className={clsx(
              "absolute bottom-1 z-20 rounded-full bg-light-bg p-1 text-sm leading-none opacity-0 shadow transition-opacity group-hover:opacity-100 group-focus-within:opacity-100 focus-visible:opacity-100 dark:bg-dark-tertiary",
              FOCUS_RING,
              isFromMe ? "-left-9" : "-right-9",
            )}
          >
            🙂
          </button>

          {showReactionPicker && (
            <div
              className={clsx(
                "absolute bottom-9 z-9999 flex w-max items-center gap-1 rounded-full bg-light-bg px-2 py-1 shadow-lg dark:bg-dark-tertiary",
                isFromMe ? "right-0" : "left-0",
              )}
            >
              {QUICK_REACTIONS.map(emoji => (
                <button
                  key={emoji}
                  onClick={() => sendReaction(emoji)}
                  className={clsx(
                    "rounded-full px-1 text-xl leading-none transition-all duration-150 hover:scale-125 hover:-translate-y-1",
                    myReaction === emoji && "bg-green/30 scale-110",
                  )}
                >
                  {emoji}
                </button>
              ))}
              <button
                onClick={() => {
                  setShowFullEmoji(true)
                  setShowReactionPicker(false)
                }}
                title="More"
                className="ml-1 flex h-6 w-6 items-center justify-center rounded-full bg-black/10 text-sm dark:bg-white/10"
              >
                +
              </button>
            </div>
          )}

          {showFullEmoji && (
            <div className="absolute bottom-9 z-9999" style={isFromMe ? { right: 0 } : { left: 0 }}>
              <Suspense
                fallback={
                  <div className="rounded bg-light-bg p-2 text-xs shadow dark:bg-dark-tertiary">
                    Loading…
                  </div>
                }
              >
                <EmojiPicker
                  onEmojiSelect={(e: any) => sendReaction(e.native)}
                  onClickOutside={() => setShowFullEmoji(false)}
                  theme="auto"
                  previewPosition="none"
                  skinTonePosition="none"
                />
              </Suspense>
            </div>
          )}
          {/* Message Menu - positioned at top right corner */}
          <MessageMenu
            messageId={message.Info.ID}
            chatId={chatId}
            isFromMe={isFromMe}
            isPinned={isPinned}
            messageBody={mediaBody}
            onPin={handlePin}
            onReply={handleReply}
            onCopy={handleCopy}
            onReact={handleReact}
            onEdit={handleEdit}
            onDelete={handleDelete}
            onForward={handleForward}
            onStar={handleStar}
            onMessageInfo={() => {
              setShowReactionPicker(false)
              setShowFullEmoji(false)
              setShowReactionDetails(false)
              setShowReaderDetails(true)
            }}
          />
          {forwardTarget === message.Info.ID && (
            <ForwardDialog
              sourceJID={chatId}
              messageID={message.Info.ID}
              onClose={() => setForwardTarget(null)}
            />
          )}

          {!isAnnounceGroup && !isFromMe && chatId.endsWith("@g.us") && firstInGroup && (
            <div className="flex items-baseline justify-between gap-4 mb-0.5 pt-0.5">
              <span className="flex min-w-0 items-baseline gap-1">
                <button
                  type="button"
                  onClick={event => openSenderActions(event.currentTarget)}
                  aria-label={`Contact actions for ${senderName}`}
                  className="max-w-full truncate text-left text-[11px] font-semibold hover:underline underline-offset-2"
                  style={{ color: senderColor }}
                >
                  {senderName}
                </button>
                {senderRole && <MemberRoleTag role={senderRole} />}
              </span>
              {/* WhatsApp shows the phone number next to the name for senders
                  that aren't saved contacts (pushName-only, "~"-prefixed). */}
              {senderName.startsWith("~") && senderPhone && (
                <span className="shrink-0 text-[11px] text-black/70 dark:text-white/70">
                  {senderPhone}
                </span>
              )}
            </div>
          )}
          {message.forwarded && (
            <div className="text-[10px] flex gap-1 italic items-center opacity-75 mb-1">
              <span aria-hidden="true">
                <ForwardedIcon />
              </span>
              Forwarded
            </div>
          )}
          {contextInfo?.quotedMessage && (
            <QuotedMessage contextInfo={contextInfo} onQuotedClick={onQuotedClick} />
          )}
          <div className="text-sm break-words whitespace-pre-wrap">{renderContent()}</div>
          <InlineDownloadProgress messageId={message.Info.ID} />
          {!isTextContent && <div className="mt-1 flex justify-end">{timeMeta(false)}</div>}

          {/* Reactions */}
          {reactions.length > 0 && (
            <button
              ref={reactionPillRef}
              type="button"
              aria-label="Who reacted"
              onClick={() => {
                setShowReactionDetails(true)
                setShowReaderDetails(false)
                setShowReactionPicker(false)
                setShowFullEmoji(false)
              }}
              className={clsx(
                "absolute -bottom-3 z-9999 cursor-pointer rounded-full transition-transform duration-150 hover:-translate-y-0.5",
                FOCUS_RING,
                isFromMe ? "right-2" : "left-2",
              )}
            >
              <ReactionBubble reactions={reactions} isFromMe={isFromMe} />
            </button>
          )}

          {showReactionDetails && reactions.length > 0 && (
            <ReactionDetails
              reactions={reactions}
              isFromMe={isFromMe}
              messageText={htmlToPlainText(
                content?.conversation || content?.extendedTextMessage?.text || "",
              )}
              anchorRef={reactionPillRef}
              onClose={() => setShowReactionDetails(false)}
            />
          )}

          {showReaderDetails && !isPending && (
            <ReaderDetails
              chatId={chatId}
              messageId={message.Info.ID}
              anchorRef={receiptAnchorRef}
              onClose={() => setShowReaderDetails(false)}
            />
          )}
        </div>
      </div>

      <ConfirmDialog
        open={pendingDelete}
        title={
          isFromMe
            ? "Delete for everyone — this cannot be undone"
            : "Delete for me — this cannot be undone"
        }
        description={
          isFromMe
            ? "The message will be removed for everyone in this chat. There is no undo and no way to restore it."
            : "The message will be removed from this device only. Others still see it, and there is no undo here."
        }
        confirmLabel={isFromMe ? "Delete for everyone" : "Delete for me"}
        cancelLabel="Keep message"
        tone="danger"
        onConfirm={confirmDelete}
        onCancel={() => setPendingDelete(false)}
      />
    </>
  )
}

export const MessagePreview = () => {
  return (
    <div className="flex flex-col gap-3 w-65">
      <div className="flex justify-start">
        <div
          className="max-w-[80%] px-3 py-2 rounded-lg text-sm shadow-sm
            bg-received-bubble-bg dark:bg-received-bubble-dark-bg 
            text-received-bubble-text dark:text-received-bubble-dark-text"
        >
          hey 👋
        </div>
      </div>
      <div className="flex justify-end">
        <div
          className="max-w-[80%] px-3 py-2 rounded-lg text-sm shadow-sm
            bg-sent-bubble-bg dark:bg-sent-bubble-dark-bg 
            text-sent-bubble-text dark:text-sent-bubble-dark-text"
        >
          what's up 😎
        </div>
      </div>
    </div>
  )
}
