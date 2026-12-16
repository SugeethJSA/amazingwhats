import React, { lazy, Suspense, useState, useRef, useEffect, useId } from "react"
import { createPortal } from "react-dom"
import clsx from "clsx"
import {
  EmojiIcon,
  AttachIcon,
  SendIcon,
  CloseIcon,
  UserAvatar,
  PhotosIcon,
  DocumentIcon,
  PollIcon,
  ContactIcon,
  LocationIcon,
} from "../../assets/svgs/chat_icons"
import {
  GetCachedAvatar,
  SendLocation,
  PickAttachmentFile,
  ListQuickReplies,
  CreateQuickReply,
  DeleteQuickReply,
  FetchLinkPreview,
} from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import type { Message } from "../../store/types"
import { useContactStore } from "../../store/useContactStore"
import { useUIStore } from "../../store"
import { registerShortcut } from "../../lib/shortcuts"
import { sanitizeHtml } from "../../lib/utils"
import { PollDialog } from "./PollDialog"
import { ContactShareDialog } from "./ContactShareDialog"
import { useVoiceRecorder } from "../../hooks/useVoiceRecorder"
import { GifPicker } from "./GifPicker"
import { useAppSettingsStore } from "../../store/useAppSettingsStore"
import { LinkPreview, type LinkPreviewData } from "./LinkPreview"

const EmojiPicker = lazy(() => import("./EmojiPickerLazy"))
/** Mirrors the API's QuickReply JSON shape; kept local so the picker does not
 *  depend on generated binding types being present before regeneration. */
interface QuickReplyItem {
  id: string
  shortcut: string
  message: string
  keywords: string[]
  createdAt: number
}

/**
 * Real link-preview metadata handed to the send payload. Every field comes
 * from the backend FetchLinkPreview call behind the displayed composer card;
 * nothing here is invented. `url` is the URL the user actually typed so the
 * receiver can match it against the message text.
 */
export interface SentLinkPreviewPayload {
  url: string
  title: string
  description: string
  image_url?: string
}

interface ChatInputProps {
  chatId: string
  disabled?: boolean
  inputText: string
  pastedImage: string | null
  selectedFile: File | null
  selectedFileType: string
  showEmojiPicker: boolean
  textareaRef: React.RefObject<HTMLTextAreaElement | null>
  fileInputRef: React.RefObject<HTMLInputElement | null>
  emojiPickerRef: React.RefObject<HTMLDivElement | null>
  emojiButtonRef: React.RefObject<HTMLButtonElement | null>
  replyingTo: Message | null
  mentionableContacts: any[]
  onInputChange: (e: React.ChangeEvent<HTMLTextAreaElement>) => void
  onKeyDown: (e: React.KeyboardEvent) => void
  onPaste: (e: React.ClipboardEvent<HTMLTextAreaElement>) => void
  onSendMessage: () => void
  /** Reports the currently displayed, sendable preview to the send owner. */
  onComposerPreviewChange?: (preview: SentLinkPreviewPayload | null) => void
  onFileSelect: (e: React.ChangeEvent<HTMLInputElement>) => void
  /** Stage a real microphone recording: file, elapsed seconds, actual MIME. */
  onVoiceRecord?: (file: File, seconds: number, mime: string) => void
  onRemoveFile: () => void
  onEmojiClick: (emoji: string) => void
  onToggleEmojiPicker: () => void
  onCancelReply: () => void
  onMentionAdd: (contact: any) => void
  selectedMentions: any[]
  /** Send the selected video as an animated GIF (gifPlayback message). */
  sendAsGif?: boolean
  onToggleSendAsGif?: () => void
  /** Stage a real GIF File through the same path used for local GIF files. */
  onGifSelect?: (file: File) => void
  /** Schedule the current text draft for a future timestamp (ms epoch). */
  onScheduleMessage?: (sendAt: number) => void
}

const FILE_TYPE_ICONS = {
  image: "📷",
  video: "🎥",
  audio: "🎵",
  document: "📄",
} as const

interface IconButtonProps {
  onClick: () => void
  title: string
  children: React.ReactNode
  ref?: React.RefObject<HTMLButtonElement>
}

// One keyboard-focus treatment for this file. The outline, offset and colour
// all come from the shared --color-focus-ring token declared in style.css;
// no component-local green ring.
const FOCUS_RING =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--color-focus-ring)"

/** Clock + plus: the WhatsApp-style "schedule message" affordance. */
const ScheduleIcon = () => (
  <svg viewBox="0 0 24 24" width="22" height="22" fill="currentColor" aria-hidden="true">
    <title>ic-schedule</title>
    <path d="M12 22a10.1 10.1 0 0 1-9.21-6.1A9.74 9.74 0 0 1 2 12a10.1 10.1 0 0 1 6.1-9.21A9.74 9.74 0 0 1 12 2a10.1 10.1 0 0 1 9.21 6.1c.53 1.22.79 2.52.79 3.9s-.26 2.68-.79 3.9a10.1 10.1 0 0 1-5.31 5.31A9.74 9.74 0 0 1 12 22Zm0-2a7.7 7.7 0 0 0 5.66-2.34A7.71 7.71 0 0 0 20 12a7.7 7.7 0 0 0-2.34-5.66A7.71 7.71 0 0 0 12 4a7.7 7.7 0 0 0-5.66 2.34A7.71 7.71 0 0 0 4 12c0 2.23.78 4.13 2.34 5.68A7.72 7.72 0 0 0 12 20Z" />
    <path d="M12 11.6V8a1 1 0 1 0-2 0v4c0 .27.1.5.3.7l3 3a1 1 0 0 0 1.4-1.4l-2.7-2.7Z" />
  </svg>
)

/** Local, original glyphs — no bundled brand assets. */
const AudioIcon = () => (
  <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true">
    <path d="M12 3a1 1 0 0 1 1 1v11.55a3.5 3.5 0 1 1-2-3.16V7.5l8 2v7.05a3.5 3.5 0 1 1-2-3.16V8.2a1 1 0 0 0-.75-.97l-5-1.25A1 1 0 0 1 12 3Z" />
  </svg>
)

const MicIcon = () => (
  <svg viewBox="0 0 24 24" width="22" height="22" fill="currentColor" aria-hidden="true">
    <path d="M12 15a3.5 3.5 0 0 0 3.5-3.5V6a3.5 3.5 0 1 0-7 0v5.5A3.5 3.5 0 0 0 12 15Zm6-3.5a6 6 0 0 1-5 5.92V21h2v1H9v-1h2v-3.58a6 6 0 0 1-5-5.92h2a4 4 0 0 0 8 0h2Z" />
  </svg>
)

/** Local bolt glyph for saved quick replies — no bundled brand assets. */
const QuickRepliesIcon = () => (
  <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true">
    <path d="M13 2 5 13h6l-1 9 8-11h-6l1-9Z" />
  </svg>
)

/** Local grid glyph for GIF search — no bundled brand assets. */
const GifIcon = () => (
  <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true">
    <path d="M3 3h8v8H3V3Zm2 2v4h4V5H5Zm8-2h8v8h-8V3Zm2 2v4h4V5h-4ZM3 13h8v8H3v-8Zm2 2v4h4v-4H5Zm8-2h8v8h-8v-8Zm2 2v4h4v-4h-4Z" />
  </svg>
)

/** Guess a usable audio MIME when the native picker does not report one. */
const audioMimeForName = (name: string): string => {
  const ext = name.toLowerCase().split(".").pop() ?? ""
  const map: Record<string, string> = {
    mp3: "audio/mpeg",
    m4a: "audio/mp4",
    aac: "audio/aac",
    ogg: "audio/ogg",
    oga: "audio/ogg",
    wav: "audio/wav",
    flac: "audio/flac",
    opus: "audio/opus",
    webm: "audio/webm",
  }
  return map[ext] ?? "audio/mpeg"
}

const isAudioPick = (mimetype: string, name: string): boolean =>
  mimetype.toLowerCase().startsWith("audio/") ||
  /\.(mp3|m4a|aac|ogg|oga|wav|flac|opus|webm)$/i.test(name)

const formatVoiceDuration = (totalSeconds: number): string => {
  const s = Math.max(0, Math.floor(totalSeconds))
  return `${String(Math.floor(s / 60)).padStart(2, "0")}:${String(s % 60).padStart(2, "0")}`
}

// The extension follows the MIME MediaRecorder actually produced — a WebM
// recording is never renamed as Ogg. The MIME on the File stays authoritative.
const voiceFileExtension = (mime: string): string => {
  const value = mime.toLowerCase()
  if (value.includes("ogg")) return "ogg"
  if (value.includes("webm")) return "webm"
  if (value.includes("mp4")) return "m4a"
  // Browser default with no reported MIME still needs a filename; no format
  // claim is made in the UI in that case.
  return "webm"
}

// Contact names are inserted into a RegExp for mention highlighting. Escape
// regex metacharacters so a name like " Ada (work) [admin]" cannot throw.
const escapeRegExp = (value: string) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")

/**
 * First explicit http(s) URL in a draft.
 *
 * Deliberately NOT anchored to whitespace or word boundaries: a link typed in
 * a sentence ("see https://example.com/a today") must still be detected. Only
 * characters that cannot be part of a typed URL end the match. Trailing
 * sentence punctuation is trimmed; a wrapping bracket/paren is only removed
 * when the text just before the URL opened it, so balanced parentheses that
 * belong to the URL itself (e.g. Wikipedia "Foo_(bar)") are preserved instead
 * of being silently truncated.
 *
 * Only explicit schemes are accepted, matching the backend fetcher — a bare
 * "example.com" is never turned into a guessed URL.
 */
const findDraftURL = (text: string): string | null => {
  const match = /https?:\/\/[^\s<>"'`\[\]]+/i.exec(text)
  if (!match) return null
  let candidate = match[0].replace(/[.,;:!?]+$/, "")

  const before = match.index > 0 ? text[match.index - 1] : ""
  const wrapperClose: Record<string, string> = { "(": ")", "{": "}" }
  const expectedClose = wrapperClose[before]
  if (expectedClose && candidate.endsWith(expectedClose)) {
    candidate = candidate.slice(0, -1).replace(/[.,;:!?]+$/, "")
  } else if (!expectedClose && /[)}]$/.test(candidate)) {
    // No wrapper before the URL: an unmatched closing bracket is punctuation.
    const opens = (candidate.match(/[({]/g) ?? []).length
    const closes = (candidate.match(/[)}]/g) ?? []).length
    if (closes > opens) candidate = candidate.slice(0, -1)
  }

  try {
    const parsed = new URL(candidate)
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null
    return candidate
  } catch {
    return null
  }
}

/** Minimal shape of a cancellable Wails binding call, so a stale preview
 *  request can be aborted when the draft changes. */
interface CancellableRequest {
  cancel: () => void
}

const formatFileSize = (bytes: number) => {
  if (!bytes) return "0 B"
  const k = 1024
  const sizes = ["B", "KB", "MB", "GB", "TB"]
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + " " + sizes[i]
}

const IconButton = React.forwardRef<HTMLButtonElement, IconButtonProps>(
  ({ onClick, title, children }, ref) => (
    <button
      ref={ref}
      type="button"
      onClick={onClick}
      className={`p-2 hover:bg-light-tertiary dark:hover:bg-gray-700 rounded-full transition-colors ${FOCUS_RING}`}
      title={title}
      aria-label={title}
    >
      {children}
    </button>
  ),
)
IconButton.displayName = "IconButton"

interface FilePreviewProps {
  file: File
  fileType: string
  onRemove: () => void
  /** Video/gif files can be sent as an animated GIF (gifPlayback message). */
  gifEnabled?: boolean
  onToggleGif?: () => void
}

const FilePreview = ({ file, fileType, onRemove, gifEnabled, onToggleGif }: FilePreviewProps) => (
  <div className="mb-2 flex items-center gap-2 rounded-xl bg-light-secondary p-2 dark:bg-gray-700">
    <div className="flex-1">
      <div className="flex items-center gap-2">
        {FILE_TYPE_ICONS[fileType as keyof typeof FILE_TYPE_ICONS]}
        <span className="text-sm text-light-muted dark:text-gray-300 truncate">{file.name}</span>
        {fileType === "gif" && (
          <span className="rounded bg-green/15 px-1.5 py-0.5 text-[10px] font-semibold uppercase text-green">
            GIF
          </span>
        )}
      </div>
      <span className="text-xs text-light-muted dark:text-dark-muted">
        {formatFileSize(file.size)}
      </span>
    </div>
    {(fileType === "video" || fileType === "gif") && onToggleGif && (
      <button
        type="button"
        onClick={onToggleGif}
        title="Send as an animated GIF (loops instead of playing like a video)"
        aria-label="Send as an animated GIF"
        aria-pressed={!!gifEnabled}
        className={clsx(
          "rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors",
          FOCUS_RING,
          gifEnabled
            ? "border-green bg-green text-action-ink"
            : "border-light-border dark:border-white/15 text-light-muted dark:text-gray-200 hover:bg-light-tertiary dark:hover:bg-gray-600",
        )}
      >
        GIF
      </button>
    )}
    <button
      type="button"
      onClick={onRemove}
      className={`rounded p-1 text-danger-ink hover:text-danger-deep dark:text-danger-soft ${FOCUS_RING}`}
      title="Remove file"
      aria-label="Remove attached file"
    >
      ×
    </button>
  </div>
)

interface ImagePreviewProps {
  imageSrc: string
  onRemove: () => void
}

const ImagePreview = ({ imageSrc, onRemove }: ImagePreviewProps) => (
  <div className="mb-2 relative inline-block">
    <img
      src={imageSrc}
      alt="Pasted"
      className="max-h-40 rounded-lg"
      loading="lazy"
      decoding="async"
    />
    <button
      type="button"
      onClick={onRemove}
      className={clsx(
        "absolute top-1 right-1",
        "bg-danger text-white rounded-full",
        "w-6 h-6 flex items-center justify-center",
        "hover:brightness-110 transition-colors",
        FOCUS_RING,
      )}
      title="Remove image"
      aria-label="Remove pasted image"
    >
      ×
    </button>
  </div>
)

export function ChatInput({
  chatId,
  disabled = false,
  inputText,
  pastedImage,
  selectedFile,
  selectedFileType,
  showEmojiPicker,
  textareaRef,
  fileInputRef,
  emojiPickerRef,
  emojiButtonRef,
  replyingTo,
  mentionableContacts,
  onInputChange,
  onKeyDown,
  onPaste,
  onSendMessage,
  onComposerPreviewChange,
  onFileSelect,
  onVoiceRecord,
  onRemoveFile,
  onEmojiClick,
  onToggleEmojiPicker,
  onCancelReply,
  onMentionAdd,
  selectedMentions,
  sendAsGif,
  onToggleSendAsGif,
  onGifSelect,
  onScheduleMessage,
}: ChatInputProps) {
  const [mentionSuggestions, setMentionSuggestions] = useState<any[]>([])
  const [attachMenuOpen, setAttachMenuOpen] = useState(false)
  // The attach menu collapses its two least-used actions into a "More" level,
  // so no single decision point shows more than four choices.
  const [attachSubmenuOpen, setAttachSubmenuOpen] = useState(false)
  const [pollOpen, setPollOpen] = useState(false)
  const [contactOpen, setContactOpen] = useState(false)
  const [locationOpen, setLocationOpen] = useState(false)
  const [latInput, setLatInput] = useState("")
  const [lngInput, setLngInput] = useState("")
  const [placeName, setPlaceName] = useState("")
  const [fileAccept, setFileAccept] = useState("image/*,video/*,audio/*,.pdf,.doc,.docx")
  const [showSuggestions, setShowSuggestions] = useState(false)
  const [mentionAvatars, setMentionAvatars] = useState<Record<string, string>>({})
  const [loadingAvatars, setLoadingAvatars] = useState<Record<string, boolean>>({})
  const [locationSending, setLocationSending] = useState(false)
  const [locationError, setLocationError] = useState("")
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [scheduleAt, setScheduleAt] = useState("")
  const [gifPickerOpen, setGifPickerOpen] = useState(false)
  const [quickRepliesOpen, setQuickRepliesOpen] = useState(false)
  const [quickReplies, setQuickReplies] = useState<QuickReplyItem[]>([])
  const [quickRepliesLoading, setQuickRepliesLoading] = useState(false)
  const [quickReplyShortcut, setQuickReplyShortcut] = useState("")
  const [quickReplyMessage, setQuickReplyMessage] = useState("")
  const [quickReplySaving, setQuickReplySaving] = useState(false)
  const [quickReplyError, setQuickReplyError] = useState("")

  const addNotification = useUIStore(state => state.addNotification)
  const giphyApiKey = useAppSettingsStore(state => state.giphyApiKey)
  const disableLinkPreviews = useAppSettingsStore(state => state.disableLinkPreviews)
  const voiceRecorder = useVoiceRecorder()

  // Composer link preview: after a short debounce, ask the backend for real
  // metadata about the first http(s) URL in the draft. This is display-only —
  // typing, sending, mentions and attachments keep their existing behaviour.
  const [composerPreview, setComposerPreview] = useState<LinkPreviewData | null>(null)
  const previewTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const previewRequestRef = useRef<CancellableRequest | null>(null)
  const previewSeqRef = useRef(0)
  const renderedPreviewURLRef = useRef<string | null>(null)
  const dismissedRef = useRef<{ text: string; url: string } | null>(null)

  const clearComposerPreview = () => {
    renderedPreviewURLRef.current = null
    setComposerPreview(null)
  }

  useEffect(() => {
    const seq = ++previewSeqRef.current
    if (previewTimerRef.current !== null) {
      clearTimeout(previewTimerRef.current)
      previewTimerRef.current = null
    }
    previewRequestRef.current?.cancel()
    previewRequestRef.current = null

    const url = findDraftURL(inputText)
    const dismissal = dismissedRef.current
    if (dismissal && dismissal.url === url && dismissal.text === inputText) {
      // Dismissed for this exact URL: stay hidden until the text changes.
      clearComposerPreview()
      return
    }
    if (dismissal) dismissedRef.current = null // text changed -> previews re-enabled

    if (disableLinkPreviews || !url) {
      clearComposerPreview()
      return
    }
    if (renderedPreviewURLRef.current === url) {
      // Same URL as the card already on screen; no need to refetch per keystroke.
      return
    }
    clearComposerPreview()

    const timer = setTimeout(() => {
      previewTimerRef.current = null
      const request = FetchLinkPreview(url)
        .then(data => {
          // Re-check the setting when the fetch resolves: turning previews off
          // while a request is in flight must never render a stale card.
          if (
            seq !== previewSeqRef.current ||
            useAppSettingsStore.getState().disableLinkPreviews ||
            dismissedRef.current?.url === url
          )
            return
          const preview: LinkPreviewData = {
            url: typeof data?.url === "string" && data.url ? data.url : url,
            title: typeof data?.title === "string" ? data.title : "",
            description: typeof data?.description === "string" ? data.description : "",
            image_url: typeof data?.image_url === "string" ? data.image_url : "",
            site_name: typeof data?.site_name === "string" ? data.site_name : "",
          }
          // Only show fields the backend actually returned; never fabricate a card.
          const hasContent = !!(
            preview.title ||
            preview.description ||
            preview.image_url ||
            preview.site_name
          )
          renderedPreviewURLRef.current = hasContent ? url : null
          setComposerPreview(hasContent ? preview : null)
        })
        .catch(error => {
          const name = (error as { name?: string } | null)?.name
          if (name === "CancelError") return
          console.error("Link preview failed:", error)
          if (seq === previewSeqRef.current) clearComposerPreview()
        })
      previewRequestRef.current = request
    }, 400)
    previewTimerRef.current = timer

    return () => {
      if (previewTimerRef.current === timer) {
        clearTimeout(timer)
        previewTimerRef.current = null
      }
    }
  }, [inputText, disableLinkPreviews])

  // Unmount: never leave a debounce timer or an in-flight IPC call behind.
  useEffect(
    () => () => {
      if (previewTimerRef.current !== null) clearTimeout(previewTimerRef.current)
      previewRequestRef.current?.cancel()
    },
    [],
  )

  // Only the preview that is actually on screen AND still matches the draft is
  // eligible to be sent. Comparing against the URL used for the fetch (rather
  // than the possibly redirect-rewritten preview.url) means editing the link
  // or turning the setting off silently drops it — no stale/fabricated card.
  const sendablePreview: SentLinkPreviewPayload | null = (() => {
    if (disableLinkPreviews || !composerPreview) return null
    if (!composerPreview.title && !composerPreview.description && !composerPreview.image_url) {
      return null
    }
    const typedURL = findDraftURL(inputText)
    if (!typedURL || typedURL !== renderedPreviewURLRef.current) return null
    return {
      url: typedURL,
      title: composerPreview.title,
      description: composerPreview.description,
      ...(composerPreview.image_url ? { image_url: composerPreview.image_url } : {}),
    }
  })()

  useEffect(() => {
    onComposerPreviewChange?.(sendablePreview)
  }, [sendablePreview, onComposerPreviewChange])

  const dismissComposerPreview = () => {
    const url = findDraftURL(inputText)
    if (url) dismissedRef.current = { text: inputText, url }
    previewRequestRef.current?.cancel()
    previewRequestRef.current = null
    if (previewTimerRef.current !== null) {
      clearTimeout(previewTimerRef.current)
      previewTimerRef.current = null
    }
    clearComposerPreview()
  }
  // Distinguishes an intentional Cancel from a real recording failure while a
  // stop() is in flight, so cancelling does not show a spurious error toast.
  const voiceCancelRef = useRef(false)
  const cancelVoiceRecording = voiceRecorder.cancel
  useEffect(() => {
    // Never leave the microphone running behind a disabled composer.
    if (disabled) cancelVoiceRecording()
  }, [disabled, cancelVoiceRecording])

  // Real audio attach flow: the native GTK picker (PickAttachmentFile) returns
  // base64 bytes; we accept the file only when it is audio, then hand it to the
  // exact same onFileSelect path used by Document/Photos, so the existing
  // send pipeline handles it. There is no recording binding in this backend.
  const pickAudioFile = async () => {
    try {
      const picked = await PickAttachmentFile()
      if (!picked?.base64) return
      if (!isAudioPick(picked.mimetype || "", picked.name || "")) {
        addNotification("Choose an audio file to send.", { tone: "warning", durationMs: 4000 })
        return
      }
      const binary = atob(picked.base64)
      const bytes = new Uint8Array(binary.length)
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
      const mimetype = picked.mimetype || audioMimeForName(picked.name || "")
      const file = new File([bytes], picked.name, { type: mimetype })
      onFileSelect({
        target: { files: [file] },
      } as unknown as React.ChangeEvent<HTMLInputElement>)
    } catch (err) {
      console.error("Failed to pick audio file:", err)
      addNotification("Couldn't attach audio. Please try again.", {
        tone: "error",
        kind: "status",
      })
    }
  }

  // No-key path: narrow the existing file input to GIFs and let its onChange
  // (onFileSelect) stage the File, which sets selectedFileType to "gif".
  const pickGifFromFile = () => {
    setFileAccept("image/gif")
    setTimeout(() => fileInputRef.current?.click(), 0)
  }

  const handleStartVoiceRecording = async () => {
    const result = await voiceRecorder.start()
    if (!result.ok) {
      addNotification(result.error ?? "Couldn't start recording. Please try again.", {
        tone: "error",
        kind: "status",
      })
    }
  }

  const handleCancelVoiceRecording = () => {
    voiceCancelRef.current = true
    voiceRecorder.cancel()
  }

  const handleStopVoiceRecording = async () => {
    voiceCancelRef.current = false
    try {
      const { blob, mime, seconds } = await voiceRecorder.stop()
      if (!mime) {
        // Never relabel an unknown container as Ogg or WebM.
        addNotification("Recording format unavailable. Please try again.", {
          tone: "error",
          durationMs: 5000,
        })
        return
      }
      if (blob.size === 0) {
        addNotification("Nothing was recorded. Please try again.", {
          tone: "warning",
          durationMs: 4000,
        })
        return
      }
      const file = new File([blob], `voice-message.${voiceFileExtension(mime)}`, { type: mime })
      if (onVoiceRecord) {
        onVoiceRecord(file, seconds, mime)
      } else {
        // Hosts without onVoiceRecord still get the real recording through
        // the exact onFileSelect path used by the pick-from-disk flow.
        onFileSelect({
          target: { files: [file] },
        } as unknown as React.ChangeEvent<HTMLInputElement>)
      }
    } catch {
      if (!voiceCancelRef.current) {
        addNotification("Couldn't finish the recording. Please try again.", {
          tone: "error",
          kind: "status",
        })
      }
    }
  }

  const locationTitleId = useId()
  const locationPanelRef = useRef<HTMLDivElement>(null)
  const locationLatRef = useRef<HTMLInputElement>(null)
  const locationReturnFocusRef = useRef<HTMLElement | null>(null)

  // Alt+A opens/toggles this component's attachment dropdown (the global
  // shortcut handler won't reach here while the user is typing in the box).
  const screen = useUIStore(state => state.screen)
  useEffect(() => {
    if (screen !== "chats") return
    return registerShortcut("attach-menu", () => setAttachMenuOpen(v => !v))
  }, [screen])

  // The attach menu needs its own Escape handler; the chat-level handler would
  // otherwise close the whole conversation while the menu is still open.
  // Escape backs out of the "More" level first, then closes and returns focus
  // to the trigger. Arrow/Home/End navigation is handled on the menu element.
  useEffect(() => {
    if (!attachMenuOpen) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return
      event.preventDefault()
      event.stopPropagation()
      if (attachSubmenuOpen) {
        setAttachSubmenuOpen(false)
      } else {
        setAttachMenuOpen(false)
        attachButtonRef.current?.focus()
      }
    }
    document.addEventListener("keydown", onKey, true)
    return () => document.removeEventListener("keydown", onKey, true)
  }, [attachMenuOpen, attachSubmenuOpen])

  // The quick-reply picker owns its own Escape so it closes without also
  // closing the conversation, and returns focus to its trigger.
  useEffect(() => {
    if (!quickRepliesOpen) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return
      event.preventDefault()
      event.stopPropagation()
      setQuickRepliesOpen(false)
      quickRepliesButtonRef.current?.focus()
    }
    document.addEventListener("keydown", onKey, true)
    return () => document.removeEventListener("keydown", onKey, true)
  }, [quickRepliesOpen])

  // Move focus into the menu when it opens and into the "More" level when that
  // opens. Returning from the submenu restores focus to its trigger button.
  const submenuWasOpenRef = useRef(false)
  useEffect(() => {
    if (!attachMenuOpen) {
      submenuWasOpenRef.current = false
      return
    }
    const frame = requestAnimationFrame(() => {
      if (attachSubmenuOpen) {
        submenuWasOpenRef.current = true
        attachMenuRef.current?.querySelector<HTMLElement>('[data-attach-level="sub"]')?.focus()
      } else if (submenuWasOpenRef.current) {
        attachMoreButtonRef.current?.focus()
      } else {
        attachMenuRef.current?.querySelector<HTMLElement>('[data-attach-level="primary"]')?.focus()
      }
    })
    return () => cancelAnimationFrame(frame)
  }, [attachMenuOpen, attachSubmenuOpen])

  // Location dialog: focus the first field on open, Escape closes, Tab stays in
  // the dialog, and focus returns to the attachment trigger on close.
  useEffect(() => {
    if (!locationOpen) return
    locationReturnFocusRef.current = (document.activeElement as HTMLElement | null) ?? null
    locationLatRef.current?.focus()
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault()
        event.stopPropagation()
        setLocationOpen(false)
        return
      }
      if (event.key !== "Tab" || !locationPanelRef.current) return
      const focusables = Array.from(
        locationPanelRef.current.querySelectorAll<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), [href], [tabindex]:not([tabindex="-1"])',
        ),
      )
      if (focusables.length === 0) return
      const first = focusables[0]
      const last = focusables[focusables.length - 1]
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault()
        last.focus()
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault()
        first.focus()
      }
    }
    document.addEventListener("keydown", onKey, true)
    return () => {
      document.removeEventListener("keydown", onKey, true)
      const target = locationReturnFocusRef.current?.isConnected
        ? locationReturnFocusRef.current
        : attachButtonRef.current
      target?.focus()
    }
  }, [locationOpen])

  const avatarCacheRef = useRef<Record<string, string>>({})
  const suggestionsRef = useRef<HTMLDivElement>(null)
  const backdropRef = useRef<HTMLDivElement>(null)
  const attachButtonRef = useRef<HTMLButtonElement>(null)
  const attachMenuRef = useRef<HTMLDivElement>(null)
  const attachMoreButtonRef = useRef<HTMLButtonElement>(null)
  const quickRepliesButtonRef = useRef<HTMLButtonElement>(null)

  // Backdrop click / Escape-equivalent dismissal: close both levels and put
  // focus back where it came from. Item actions manage their own focus (they
  // open a dialog or a file picker), so they close without this restoration.
  const dismissAttachMenu = () => {
    setAttachMenuOpen(false)
    setAttachSubmenuOpen(false)
    attachButtonRef.current?.focus()
  }

  // Standard menu roving-focus: arrows wrap, Home/End jump to the extremes.
  // Escape is handled at the document level so it also works if focus ever
  // leaves the menu.
  const onAttachMenuKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const container = attachMenuRef.current
    if (!container) return
    if (
      event.key !== "ArrowDown" &&
      event.key !== "ArrowUp" &&
      event.key !== "Home" &&
      event.key !== "End"
    ) {
      return
    }
    const items = Array.from(
      container.querySelectorAll<HTMLElement>('[role="menuitem"]:not([disabled])'),
    )
    if (items.length === 0) return
    event.preventDefault()
    const current = items.indexOf(document.activeElement as HTMLElement)
    let next: number
    if (event.key === "Home") next = 0
    else if (event.key === "End") next = items.length - 1
    else if (event.key === "ArrowDown") next = current < 0 ? 0 : (current + 1) % items.length
    else next = current < 0 ? items.length - 1 : (current - 1 + items.length) % items.length
    items[next]?.focus()
  }

  const handleScroll = () => {
    if (textareaRef.current && backdropRef.current) {
      backdropRef.current.scrollTop = textareaRef.current.scrollTop
    }
  }

  // Keep the textarea and its highlight backdrop the same height. Without
  // this the textarea stays one row tall, wraps internally and the caret
  // appears offset from the rendered text.
  useEffect(() => {
    const el = textareaRef.current
    const backdrop = backdropRef.current
    if (!el) return
    el.style.height = "auto"
    const next = Math.min(el.scrollHeight, 128)
    el.style.height = `${next}px`
    if (backdrop) backdrop.style.height = `${next}px`
  }, [inputText, textareaRef, backdropRef])

  const renderHighlightedText = () => {
    if (!inputText) return null
    if (selectedMentions.length === 0) return inputText

    const mentionNames = selectedMentions.map(m => {
      let name = m.full_name
      if (!name) {
        if (m.push_name) name = `~ ${m.push_name}`
        else name = m.short || m.phno
      }
      return "@" + name
    })
    if (mentionNames.length === 0) return inputText

    // Escape each name before building the alternation: an unescaped "(" or
    // "[" in a contact name would throw and take down the composer render.
    const pattern = new RegExp(`(${mentionNames.map(escapeRegExp).join("|")})`, "g")
    const parts = inputText.split(pattern)

    return parts.map((part, index) => {
      if (mentionNames.includes(part)) {
        return (
          <span key={index} className="text-(--color-green-ink)">
            {part}
          </span>
        )
      }
      return <span key={index}>{part}</span>
    })
  }

  const handleInputChange = (e: React.ChangeEvent<HTMLTextAreaElement>) => {
    const value = e.target.value
    onInputChange(e)

    // Check for mention trigger
    // Match an @ token at the caret even when the name has spaces, dots or
    // non-Latin characters; \w would stop at the first space or accent.
    const mentionMatch = value.match(/@([^\s@]*)$/)
    if (mentionMatch) {
      const query = mentionMatch[1].toLowerCase()
      const matches = mentionableContacts
        .map((contact: any) => ({
          contact,
          name: (
            (contact.full_name && contact.full_name) ||
            (contact.push_name && contact.push_name) ||
            contact.short ||
            contact.phno ||
            ""
          ).toLowerCase(),
        }))
        .filter((c: any) => c.name.includes(query))
        .slice(0, 5)

      setMentionSuggestions(matches.map((m: any) => m.contact))
      setShowSuggestions(matches.length > 0)
    } else {
      setShowSuggestions(false)
    }
  }

  const handleSuggestionClick = (contact: any) => {
    let name = contact.full_name
    if (!name) {
      if (contact.push_name) {
        name = `~ ${contact.push_name}`
      } else {
        name = contact.short || contact.phno
      }
    }
    const newText = inputText.replace(/@[^\s@]*$/, `@${name} `)
    const fakeEvent = {
      target: { value: newText },
    } as React.ChangeEvent<HTMLTextAreaElement>
    onInputChange(fakeEvent)
    setShowSuggestions(false)
    onMentionAdd(contact)
  }

  const hasContent = inputText.trim() || pastedImage || selectedFile
  const [senderName, setSenderName] = useState<string>("")
  const [senderColor, setSenderColor] = useState<string>("")
  const [loadingSenderName, setLoadingSenderName] = useState<boolean>(false)
  const getContactName = useContactStore(state => state.getContactName)
  const getContactColor = useContactStore(state => state.getContactColor)

  useEffect(() => {
    if (!replyingTo || replyingTo.Info.IsFromMe) {
      setSenderName("")
      setSenderColor("")
      setLoadingSenderName(false)
      return
    }

    const participant = replyingTo.Info.Sender
    if (participant) {
      let mounted = true
      setLoadingSenderName(true)
      getContactName(participant)
        .then((contactName: string) => {
          if (!mounted) return
          if (contactName) setSenderName(contactName)
        })
        .catch(() => {})
        .finally(() => {
          if (!mounted) return
          setLoadingSenderName(false)
        })
      getContactColor(participant)
        .then((color: string) => {
          if (!mounted) return
          if (color) setSenderColor(color)
        })
        .catch(() => {})

      return () => {
        mounted = false
      }
    }
  }, [replyingTo, getContactName, getContactColor])

  useEffect(() => {
    const loadAvatars = async () => {
      const contactsToLoad = mentionSuggestions.filter(
        contact => !(contact.phno in avatarCacheRef.current),
      )

      if (contactsToLoad.length === 0) {
        const cached: Record<string, string> = {}
        for (const contact of mentionSuggestions) {
          cached[contact.phno] = avatarCacheRef.current[contact.phno] || ""
        }
        setMentionAvatars(cached)
        return
      }

      setLoadingAvatars(prev => {
        const next = { ...prev }
        for (const contact of contactsToLoad) {
          next[contact.phno] = true
        }
        return next
      })

      // Load avatars for contacts not in cache. "@all" is a non-JID mention
      // with no profile picture, so never send it to the avatar RPC.
      for (const contact of contactsToLoad) {
        if (contact.isAll) continue
        try {
          const userJid = contact.raw_jid
          const avatar = await GetCachedAvatar(userJid, false)
          avatarCacheRef.current[contact.phno] = avatar || ""
        } catch (err) {
          console.error("Failed to load avatar for", contact.phno, err)
          avatarCacheRef.current[contact.phno] = ""
        }
      }

      // Clear loading state
      setLoadingAvatars(prev => {
        const next = { ...prev }
        for (const contact of contactsToLoad) {
          next[contact.phno] = false
        }
        return next
      })

      // Update avatars state from cache
      const updated: Record<string, string> = {}
      for (const contact of mentionSuggestions) {
        updated[contact.phno] = avatarCacheRef.current[contact.phno] || ""
      }
      setMentionAvatars(updated)
    }

    if (mentionSuggestions.length > 0) {
      loadAvatars()
    } else {
      setMentionAvatars({})
    }
  }, [mentionSuggestions])

  const handleEmojiSelect = (emoji: any) => {
    onEmojiClick(emoji.native)
  }

  // Quick replies are real saved entries (see api/quick_replies.go). The
  // picker loads them on open; create/delete go through bindings and never
  // fabricate local-only entries when the backend write fails.
  const loadQuickReplies = async () => {
    setQuickRepliesLoading(true)
    setQuickReplyError("")
    try {
      const items = await ListQuickReplies()
      setQuickReplies(Array.isArray(items) ? items : [])
    } catch (err) {
      console.error("Failed to load quick replies:", err)
      setQuickReplies([])
      setQuickReplyError("Couldn't load quick replies.")
    } finally {
      setQuickRepliesLoading(false)
    }
  }

  const toggleQuickReplies = () => {
    const next = !quickRepliesOpen
    setQuickRepliesOpen(next)
    setQuickReplyError("")
    if (next) void loadQuickReplies()
  }

  const insertQuickReply = (text: string) => {
    const el = textareaRef.current
    const start = el?.selectionStart ?? inputText.length
    const end = el?.selectionEnd ?? inputText.length
    const next = inputText.slice(0, start) + text + inputText.slice(end)
    onInputChange({ target: { value: next } } as React.ChangeEvent<HTMLTextAreaElement>)
    setQuickRepliesOpen(false)
    requestAnimationFrame(() => {
      const caret = Math.min(start + text.length, next.length)
      el?.focus()
      el?.setSelectionRange(caret, caret)
    })
  }

  const saveQuickReply = async () => {
    const shortcut = quickReplyShortcut.trim()
    const message = quickReplyMessage.trim()
    if (!shortcut || !message) {
      setQuickReplyError("Enter both a shortcut and a message.")
      return
    }
    setQuickReplySaving(true)
    setQuickReplyError("")
    try {
      await CreateQuickReply(shortcut, message)
      setQuickReplyShortcut("")
      setQuickReplyMessage("")
      await loadQuickReplies()
      addNotification("Quick reply saved.", { tone: "success", durationMs: 3000 })
    } catch (err) {
      console.error("Failed to create quick reply:", err)
      setQuickReplyError("Couldn't save. Check your connection and try again.")
    } finally {
      setQuickReplySaving(false)
    }
  }

  const removeQuickReply = async (id: string) => {
    try {
      await DeleteQuickReply(id)
      await loadQuickReplies()
    } catch (err) {
      console.error("Failed to delete quick reply:", err)
      setQuickReplyError("Couldn't delete that quick reply.")
    }
  }

  const renderReplyPreview = () => {
    if (!replyingTo) return null
    const content = replyingTo.Content
    const previewText =
      content?.conversation ||
      content?.extendedTextMessage?.text ||
      (content?.imageMessage ? "📷 Photo" : undefined) ||
      (content?.videoMessage ? "🎥 Video" : undefined) ||
      (content?.audioMessage ? "🎵 Audio" : undefined) ||
      (content?.documentMessage ? "📄 Document" : undefined) ||
      (content?.stickerMessage ? "Sticker" : undefined) ||
      "Message"

    const senderLabel = replyingTo.Info.IsFromMe
      ? "You"
      : senderName || replyingTo.Info.PushName || "Contact"

    return (
      <div className="mb-2 flex items-start gap-2 rounded-md bg-black/5 dark:bg-white/10 p-2 text-xs">
        <div className="flex-1 min-w-0">
          <div
            className="font-semibold flex items-center gap-2"
            style={{ color: replyingTo.Info.IsFromMe ? undefined : senderColor }}
          >
            {loadingSenderName && (
              <span className="w-3 h-3 rounded-full border-2 border-green-600 border-t-transparent animate-spin" />
            )}
            {senderLabel}
          </div>
          <div
            className="line-clamp-2 opacity-80"
            dangerouslySetInnerHTML={{ __html: sanitizeHtml(previewText) }}
          />
        </div>
        <button
          type="button"
          onClick={onCancelReply}
          className={`ml-2 rounded text-light-muted hover:text-light-text dark:text-gray-300 dark:hover:text-white ${FOCUS_RING}`}
          title="Cancel reply"
          aria-label="Cancel reply"
        >
          <CloseIcon />
        </button>
      </div>
    )
  }

  if (disabled) {
    return (
      <div className="mx-3 mb-3 mt-1.5 flex items-center justify-center rounded-2xl border border-dashed border-light-border dark:border-gray-600 bg-light-secondary/50 dark:bg-gray-800/30 px-4 py-3">
        <span className="text-sm text-light-muted dark:text-dark-muted">
          Only admins can send messages
        </span>
      </div>
    )
  }

  return (
    <div className="relative z-20 mx-3 mb-3 mt-1.5">
      {showEmojiPicker && (
        <div ref={emojiPickerRef} className="absolute bottom-full left-0 z-50 mb-2">
          <Suspense
            fallback={
              <div className="p-4 text-sm" role="status">
                Loading emojis…
              </div>
            }
          >
            <EmojiPicker
              onEmojiSelect={handleEmojiSelect}
              theme="auto"
              previewPosition="none"
              skinTonePosition="search"
            />
          </Suspense>
        </div>
      )}

      {/* Live voice recording: real elapsed timer, real microphone level, and
          explicit Cancel/Send. No file is staged until Send is pressed. */}
      {voiceRecorder.isRecording && (
        <div className="mb-2 rounded-xl border border-light-border bg-light-bg p-2.5 shadow-sm dark:border-white/10 dark:bg-dark-secondary">
          <div className="flex items-center gap-2.5">
            <span className="flex items-center" aria-hidden="true">
              <span className="h-2 w-2 rounded-full bg-danger" />
            </span>
            <span
              role="timer"
              aria-label={`Recording ${formatVoiceDuration(voiceRecorder.seconds)}`}
              className="font-mono text-sm tabular-nums text-light-text dark:text-dark-text"
            >
              {formatVoiceDuration(voiceRecorder.seconds)}
            </span>
            {voiceRecorder.levelSupported ? (
              <div
                role="meter"
                aria-label="Microphone level"
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={Math.round(voiceRecorder.level * 100)}
                className="flex h-5 min-w-0 flex-1 items-end gap-0.5"
              >
                {[0, 1, 2, 3, 4].map(index => (
                  <span
                    key={index}
                    aria-hidden="true"
                    className={clsx(
                      "h-full flex-1 rounded-sm transition-colors",
                      index < Math.ceil(voiceRecorder.level * 5)
                        ? "bg-green"
                        : "bg-light-tertiary dark:bg-white/10",
                    )}
                  />
                ))}
              </div>
            ) : (
              <div className="flex-1" />
            )}
            <button
              type="button"
              onClick={handleCancelVoiceRecording}
              aria-label="Cancel voice recording"
              className={clsx(
                "shrink-0 rounded-lg border border-light-border px-2.5 py-1 text-xs font-medium text-light-muted transition-colors hover:bg-light-secondary dark:border-white/15 dark:text-gray-200 dark:hover:bg-white/5",
                FOCUS_RING,
              )}
            >
              Cancel
            </button>
            <button
              type="button"
              onClick={() => void handleStopVoiceRecording()}
              aria-label="Attach voice note"
              className={clsx(
                "shrink-0 rounded-lg bg-green px-2.5 py-1 text-xs font-medium text-white transition-colors hover:bg-green-dark",
                FOCUS_RING,
              )}
            >
              Attach voice note
            </button>
          </div>
          <p className="mt-1.5 text-[11px] text-light-muted dark:text-dark-muted">
            Press Send in the composer to transmit this voice note.
          </p>
          {voiceRecorder.mime.toLowerCase().includes("webm") && (
            <p className="mt-1.5 text-[11px] text-light-muted dark:text-dark-muted">
              Ogg Opus unavailable; recording as WebM Opus.
            </p>
          )}
        </div>
      )}

      {/* Previews (pasted image / attached file / reply) sit in a card above
          the composer pill, like WhatsApp. */}
      {(pastedImage || selectedFile || replyingTo || composerPreview) && (
        <div className="mb-2 rounded-xl border border-light-border dark:border-dark-border bg-light-bg p-2 dark:bg-dark-secondary">
          {pastedImage && <ImagePreview imageSrc={pastedImage} onRemove={onRemoveFile} />}
          {selectedFile && (
            <FilePreview
              file={selectedFile}
              fileType={selectedFileType}
              onRemove={onRemoveFile}
              gifEnabled={selectedFileType === "gif" || sendAsGif}
              onToggleGif={selectedFileType === "video" ? onToggleSendAsGif : undefined}
            />
          )}
          {renderReplyPreview()}
          {composerPreview && (
            <LinkPreview
              messageId=""
              preview={composerPreview}
              composer
              onDismiss={dismissComposerPreview}
            />
          )}
        </div>
      )}
      {/* Main input row: rounded pill (emoji left, attach right) with the
          send button as a separate circle outside, WhatsApp-style. */}
      <div className="flex items-end gap-2">
        <div className="flex min-w-0 flex-1 items-end rounded-3xl border border-light-border bg-light-bg px-2 py-0.5 shadow-sm transition-colors dark:border-white/10 dark:bg-dark-secondary">
          {/* Emoji Button */}
          <IconButton ref={emojiButtonRef} onClick={onToggleEmojiPicker} title="Emoji">
            <EmojiIcon />
          </IconButton>

          {/* Quick replies: saved snippets synced to WhatsApp, inserted at the caret. */}
          <div className="relative">
            <IconButton
              ref={quickRepliesButtonRef}
              onClick={toggleQuickReplies}
              title="Quick replies"
            >
              <QuickRepliesIcon />
            </IconButton>
            {quickRepliesOpen && (
              <>
                <div className="fixed inset-0 z-40" onClick={() => setQuickRepliesOpen(false)} />
                <div
                  role="dialog"
                  aria-label="Quick replies"
                  className="absolute bottom-12 left-0 z-50 w-80 max-w-[calc(100vw-2rem)] rounded-2xl border border-light-border bg-light-bg p-3 shadow-xl dark:border-dark-border dark:bg-dark-elevated"
                >
                  <div className="mb-2 flex items-center justify-between">
                    <span className="text-sm font-semibold text-light-text dark:text-gray-100">
                      Quick replies
                    </span>
                    <button
                      type="button"
                      onClick={() => setQuickRepliesOpen(false)}
                      aria-label="Close quick replies"
                      className={`rounded p-1 text-light-muted hover:bg-light-secondary dark:hover:bg-white/5 ${FOCUS_RING}`}
                    >
                      ×
                    </button>
                  </div>
                  {quickReplyError && (
                    <p role="alert" className="mb-2 text-xs text-danger-ink dark:text-danger-soft">
                      {quickReplyError}
                    </p>
                  )}
                  <div className="max-h-48 overflow-y-auto">
                    {quickRepliesLoading ? (
                      <p className="px-2 py-3 text-xs text-light-muted dark:text-dark-muted">
                        Loading…
                      </p>
                    ) : quickReplies.length === 0 ? (
                      <p className="px-2 py-3 text-xs text-light-muted dark:text-dark-muted">
                        No quick replies yet. Add one below.
                      </p>
                    ) : (
                      quickReplies.map(item => (
                        <div
                          key={item.id}
                          className="flex items-center gap-1 rounded-lg hover:bg-light-secondary dark:hover:bg-white/5"
                        >
                          <button
                            type="button"
                            onClick={() => insertQuickReply(item.message || item.shortcut)}
                            title={item.message}
                            className={`min-w-0 flex-1 px-2 py-2 text-left ${FOCUS_RING}`}
                          >
                            <span className="block truncate text-sm font-medium text-light-text dark:text-gray-100">
                              {item.shortcut}
                            </span>
                            <span className="block truncate text-xs text-light-muted dark:text-dark-muted">
                              {item.message}
                            </span>
                          </button>
                          <button
                            type="button"
                            onClick={() => void removeQuickReply(item.id)}
                            aria-label={`Delete quick reply ${item.shortcut}`}
                            title="Delete quick reply"
                            className={`mr-1 rounded p-1 text-danger-ink hover:bg-light-tertiary dark:hover:bg-white/10 ${FOCUS_RING}`}
                          >
                            ×
                          </button>
                        </div>
                      ))
                    )}
                  </div>
                  <div className="mt-2 border-t border-light-border pt-2 dark:border-white/10">
                    <input
                      aria-label="Quick reply shortcut"
                      value={quickReplyShortcut}
                      onChange={event => setQuickReplyShortcut(event.target.value)}
                      placeholder="Shortcut"
                      maxLength={128}
                      className={`mb-1.5 w-full rounded-lg border border-light-border bg-transparent px-2 py-1.5 text-xs text-light-text dark:border-white/20 dark:text-gray-100 ${FOCUS_RING}`}
                    />
                    <textarea
                      aria-label="Quick reply message"
                      value={quickReplyMessage}
                      onChange={event => setQuickReplyMessage(event.target.value)}
                      placeholder="Message"
                      rows={2}
                      maxLength={4096}
                      className={`w-full resize-none rounded-lg border border-light-border bg-transparent px-2 py-1.5 text-xs text-light-text dark:border-white/20 dark:text-gray-100 ${FOCUS_RING}`}
                    />
                    <div className="mt-1 flex items-center justify-between gap-2">
                      <span className="text-[10px] text-light-muted dark:text-dark-muted">
                        Saved to WhatsApp and this device.
                      </span>
                      <button
                        type="button"
                        onClick={() => void saveQuickReply()}
                        disabled={
                          quickReplySaving ||
                          !quickReplyShortcut.trim() ||
                          !quickReplyMessage.trim()
                        }
                        className={`shrink-0 rounded-lg bg-green px-3 py-1 text-xs font-medium text-white disabled:opacity-40 ${FOCUS_RING}`}
                      >
                        {quickReplySaving ? "Saving…" : "Save"}
                      </button>
                    </div>
                  </div>
                </div>
              </>
            )}
          </div>

          {/* Text Input */}
          {/* No overflow-hidden here: the mention popover renders above the
              input with bottom-full and would be clipped. The textarea itself
              scrolls and min-w-0 keeps the pill inside the viewport. */}
          <div className="relative min-w-0 flex-1 rounded-xl">
            <div
              ref={backdropRef}
              className={clsx(
                "pointer-events-none absolute inset-x-0 top-0 max-h-32 overflow-hidden whitespace-pre-wrap break-words p-2 text-sm leading-5",
                "text-light-text dark:text-white",
              )}
              aria-hidden="true"
            >
              {renderHighlightedText()}
            </div>
            <textarea
              ref={textareaRef}
              value={inputText}
              onChange={handleInputChange}
              onKeyDown={onKeyDown}
              onPaste={onPaste}
              onScroll={handleScroll}
              placeholder="Message"
              aria-label="Message"
              className={clsx(
                "relative z-10 block w-full resize-none overflow-y-auto p-2 text-sm leading-5",
                "max-h-32 bg-transparent text-transparent caret-green",
                "placeholder:text-light-muted dark:placeholder:text-gray-400",
                FOCUS_RING,
              )}
              rows={1}
            />
            {/* Mention Suggestions */}
            {showSuggestions && (
              <div
                ref={suggestionsRef}
                role="listbox"
                aria-label="Contact mentions"
                className="absolute bottom-full left-0 right-0 bg-light-bg dark:bg-gray-800 border border-light-border dark:border-gray-600 rounded-lg shadow-lg z-50 max-h-40 overflow-y-auto"
              >
                {mentionSuggestions.map(contact => {
                  const avatar = mentionAvatars[contact.phno]
                  const isLoading = loadingAvatars[contact.phno]
                  return (
                    <button
                      type="button"
                      role="option"
                      aria-selected={false}
                      key={contact.phno}
                      onClick={() => handleSuggestionClick(contact)}
                      className={`w-full p-2 hover:bg-light-secondary dark:hover:bg-gray-700 cursor-pointer flex items-center gap-2 text-left ${FOCUS_RING}`}
                    >
                      <div className="w-8 h-8 rounded-full bg-light-tertiary dark:bg-gray-600 overflow-hidden flex items-center justify-center shrink-0">
                        {isLoading ? (
                          <div className="w-4 h-4 border-2 border-light-border border-t-transparent rounded-full animate-spin" />
                        ) : avatar ? (
                          <img
                            src={avatar}
                            alt={contact.full_name || contact.push_name || contact.short}
                            className="w-full h-full object-cover"
                            loading="lazy"
                            decoding="async"
                          />
                        ) : (
                          <UserAvatar />
                        )}
                      </div>
                      <span>
                        {contact.full_name || contact.push_name || contact.short || contact.phno}
                      </span>
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          {/* Attach Button + WhatsApp-style attach menu */}
          <div className="relative">
            <IconButton
              ref={attachButtonRef}
              onClick={() => setAttachMenuOpen(v => !v)}
              title="Attach"
            >
              <AttachIcon />
            </IconButton>
            {attachMenuOpen && (
              <>
                <div className="fixed inset-0 z-40" onClick={dismissAttachMenu} />
                <div
                  ref={attachMenuRef}
                  role="menu"
                  aria-label={attachSubmenuOpen ? "More attach options" : "Attach options"}
                  onKeyDown={onAttachMenuKeyDown}
                  className="absolute bottom-12 right-0 z-50 w-56 rounded-2xl bg-light-bg py-3 shadow-xl dark:bg-dark-elevated border border-light-border dark:border-dark-border"
                >
                  {attachSubmenuOpen ? (
                    <>
                      <button
                        type="button"
                        role="menuitem"
                        data-attach-level="sub"
                        onClick={() => setAttachSubmenuOpen(false)}
                        className={`w-full px-5 py-2.5 flex items-center gap-4 text-left transition-colors hover:bg-light-secondary dark:hover:bg-white/5 ${FOCUS_RING}`}
                      >
                        <svg
                          viewBox="0 0 24 24"
                          width="20"
                          height="20"
                          fill="currentColor"
                          aria-hidden="true"
                          className="text-light-text dark:text-dark-text"
                        >
                          <path d="M15.41 16.59 10.83 12l4.58-4.59L14 6l-6 6 6 6 1.41-1.41z" />
                        </svg>
                        <span className="text-sm font-medium text-light-text dark:text-dark-text">
                          Back
                        </span>
                      </button>
                      {[
                        {
                          label: "Audio file",
                          icon: <AudioIcon />,
                          color: "text-warning-bright",
                          act: () => void pickAudioFile(),
                        },
                        {
                          label: "Poll",
                          icon: <PollIcon />,
                          color: "text-purple-500",
                          act: () => setPollOpen(true),
                        },
                        {
                          label: "Contact",
                          icon: <ContactIcon />,
                          color: "text-yellow-500",
                          act: () => setContactOpen(true),
                        },
                        {
                          label: "Location",
                          icon: <LocationIcon />,
                          color: "text-danger-ink",
                          act: () => setLocationOpen(true),
                        },
                      ].map(item => (
                        <button
                          key={item.label}
                          type="button"
                          role="menuitem"
                          data-attach-level="sub"
                          onClick={() => {
                            setAttachMenuOpen(false)
                            setAttachSubmenuOpen(false)
                            item.act()
                          }}
                          className={`w-full px-5 py-2.5 flex items-center gap-4 text-left transition-colors hover:bg-light-secondary dark:hover:bg-white/5 ${FOCUS_RING}`}
                        >
                          <span className={clsx("flex items-center justify-center", item.color)}>
                            {item.icon}
                          </span>
                          <span className="text-sm font-medium text-light-text dark:text-dark-text">
                            {item.label}
                          </span>
                        </button>
                      ))}
                    </>
                  ) : (
                    <>
                      {[
                        {
                          label: "Photos & videos",
                          icon: <PhotosIcon />,
                          color: "text-link-ink",
                          act: () => {
                            setFileAccept("image/*,video/*")
                            setTimeout(() => fileInputRef.current?.click(), 0)
                          },
                        },
                        {
                          label: "Document",
                          icon: <DocumentIcon />,
                          color: "text-green",
                          act: async () => {
                            // Use the native GTK picker (no MIME filter) — the
                            // webview input with accept="*/*" offers no
                            // selectable files on some desktops.
                            try {
                              const picked = await PickAttachmentFile()
                              if (!picked?.base64) return
                              const binary = atob(picked.base64)
                              const bytes = new Uint8Array(binary.length)
                              for (let i = 0; i < binary.length; i++) {
                                bytes[i] = binary.charCodeAt(i)
                              }
                              const file = new File([bytes], picked.name, {
                                type: picked.mimetype || "application/octet-stream",
                              })
                              onFileSelect({
                                target: { files: [file] },
                              } as unknown as React.ChangeEvent<HTMLInputElement>)
                            } catch (err) {
                              console.error("Failed to pick file:", err)
                            }
                          },
                        },
                        {
                          label: "GIF",
                          icon: <GifIcon />,
                          color: "text-purple-500",
                          act: () => setGifPickerOpen(true),
                        },
                        {
                          label: "GIF from file",
                          icon: <PhotosIcon />,
                          color: "text-link-ink",
                          act: pickGifFromFile,
                        },
                      ].map(item => (
                        <button
                          key={item.label}
                          type="button"
                          role="menuitem"
                          data-attach-level="primary"
                          onClick={() => {
                            setAttachMenuOpen(false)
                            setAttachSubmenuOpen(false)
                            item.act()
                          }}
                          className={`w-full px-5 py-2.5 flex items-center gap-4 text-left transition-colors hover:bg-light-secondary dark:hover:bg-white/5 ${FOCUS_RING}`}
                        >
                          <span className={clsx("flex items-center justify-center", item.color)}>
                            {item.icon}
                          </span>
                          <span className="text-sm font-medium text-light-text dark:text-dark-text">
                            {item.label}
                          </span>
                        </button>
                      ))}
                      <button
                        ref={attachMoreButtonRef}
                        type="button"
                        role="menuitem"
                        data-attach-level="primary"
                        aria-haspopup="menu"
                        aria-expanded={attachSubmenuOpen}
                        onClick={() => setAttachSubmenuOpen(true)}
                        className={`w-full px-5 py-2.5 flex items-center gap-4 text-left transition-colors hover:bg-light-secondary dark:hover:bg-white/5 ${FOCUS_RING}`}
                      >
                        <svg
                          viewBox="0 0 24 24"
                          width="20"
                          height="20"
                          fill="currentColor"
                          aria-hidden="true"
                          className="text-light-text dark:text-dark-text"
                        >
                          <path d="M9.29 6.71a1 1 0 0 1 1.42 0l5.58 5.59a1 1 0 0 1 0 1.4l-5.58 5.59a1 1 0 1 1-1.42-1.42L14.17 12 9.29 7.12a1 1 0 0 1 0-1.41z" />
                        </svg>
                        <span className="text-sm font-medium text-light-text dark:text-dark-text">
                          More
                        </span>
                      </button>
                    </>
                  )}
                </div>
              </>
            )}
          </div>

          {/* Hidden File Input */}
          <input
            type="file"
            ref={fileInputRef}
            onChange={onFileSelect}
            className="hidden"
            accept={fileAccept}
          />
        </div>

        {/* Schedule Button - only for text drafts with content */}
        {onScheduleMessage && hasContent && (
          <div className="relative mb-0.5">
            <button
              type="button"
              onClick={() => setScheduleOpen(open => !open)}
              aria-label="Schedule message"
              title="Schedule message"
              className="flex h-10 w-10 items-center justify-center rounded-full text-light-muted transition-colors hover:bg-white/10 hover:text-gray-200 dark:text-gray-400 dark:hover:text-gray-100"
            >
              <ScheduleIcon />
            </button>
            {scheduleOpen && (
              <div className="absolute bottom-12 right-0 z-50 w-64 rounded-xl border border-light-border bg-light-bg p-3 shadow-xl dark:border-white/10 dark:bg-dark-secondary">
                <label className="block text-xs font-medium text-light-muted dark:text-gray-300">
                  Send at
                  <input
                    type="datetime-local"
                    value={scheduleAt}
                    onChange={event => setScheduleAt(event.target.value)}
                    className="mt-1 w-full rounded-lg border border-light-border bg-transparent p-2 text-sm dark:border-white/20"
                  />
                </label>
                <div className="mt-2 flex justify-end gap-2">
                  <button
                    type="button"
                    onClick={() => {
                      setScheduleOpen(false)
                      setScheduleAt("")
                    }}
                    className="rounded-lg px-2 py-1 text-xs text-light-muted hover:bg-white/10"
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      const at = new Date(scheduleAt).getTime()
                      if (!Number.isFinite(at) || at <= Date.now()) return
                      onScheduleMessage(at)
                      setScheduleOpen(false)
                      setScheduleAt("")
                    }}
                    disabled={!scheduleAt || new Date(scheduleAt).getTime() <= Date.now()}
                    className="rounded-lg bg-green px-3 py-1 text-xs text-white disabled:opacity-40"
                  >
                    Schedule
                  </button>
                </div>
              </div>
            )}
          </div>
        )}

        {/* Empty draft: the right slot starts a real microphone recording.
            With content it becomes Send. While recording the bar above owns
            Cancel/Send, so this slot is hidden. */}
        {voiceRecorder.isRecording ? null : hasContent ? (
          <button
            type="button"
            onClick={() => {
              onSendMessage()
              // The send owner already captured the preview; do not let a
              // stale card linger for the next draft.
              clearComposerPreview()
            }}
            aria-label="Send message"
            className={clsx(
              "mb-0.5 flex h-11 w-11 shrink-0 items-center justify-center rounded-full text-white shadow-sm transition-all duration-200",
              FOCUS_RING,
              "bg-green hover:scale-105 hover:bg-green-dark hover:shadow-md active:scale-95",
            )}
          >
            <SendIcon />
          </button>
        ) : (
          <button
            type="button"
            onClick={() => void handleStartVoiceRecording()}
            aria-label="Record voice message"
            title="Record voice message"
            className={clsx(
              "mb-0.5 flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-green text-white shadow-sm transition-all duration-200 hover:scale-105 hover:bg-green-dark hover:shadow-md active:scale-95",
              FOCUS_RING,
            )}
          >
            <MicIcon />
          </button>
        )}
      </div>

      {pollOpen && <PollDialog chatId={chatId} onClose={() => setPollOpen(false)} />}
      {contactOpen && <ContactShareDialog chatId={chatId} onClose={() => setContactOpen(false)} />}
      {locationOpen &&
        createPortal(
          <div
            className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
            onClick={event => {
              if (event.target === event.currentTarget) setLocationOpen(false)
            }}
          >
            <div
              ref={locationPanelRef}
              role="dialog"
              aria-modal="true"
              aria-labelledby={locationTitleId}
              className="w-[360px] max-w-full rounded-xl bg-light-bg p-4 shadow-xl dark:bg-dark-secondary"
              onClick={event => event.stopPropagation()}
            >
              <h2
                id={locationTitleId}
                className="mb-3 text-lg font-medium text-light-text dark:text-gray-100"
              >
                Send location
              </h2>
              <p className="mb-3 text-sm text-light-muted dark:text-dark-muted">
                Share your current location or enter coordinates.
              </p>
              <label
                htmlFor="location-lat"
                className="mb-1 block text-xs font-semibold uppercase tracking-wide text-light-muted dark:text-gray-300"
              >
                Latitude
              </label>
              <input
                id="location-lat"
                ref={locationLatRef}
                inputMode="decimal"
                className={`mb-2 w-full rounded-lg border border-light-border dark:border-dark-border bg-transparent px-3 py-2 text-sm placeholder:text-light-muted dark:placeholder:text-gray-400 text-light-text dark:text-gray-100 ${FOCUS_RING}`}
                placeholder="Latitude (e.g. 37.7749)"
                value={latInput}
                onChange={event => {
                  setLatInput(event.target.value)
                  setLocationError("")
                }}
              />
              <label
                htmlFor="location-lng"
                className="mb-1 block text-xs font-semibold uppercase tracking-wide text-light-muted dark:text-gray-300"
              >
                Longitude
              </label>
              <input
                id="location-lng"
                inputMode="decimal"
                className={`mb-2 w-full rounded-lg border border-light-border dark:border-dark-border bg-transparent px-3 py-2 text-sm placeholder:text-light-muted dark:placeholder:text-gray-400 text-light-text dark:text-gray-100 ${FOCUS_RING}`}
                placeholder="Longitude (e.g. -122.4194)"
                value={lngInput}
                onChange={event => {
                  setLngInput(event.target.value)
                  setLocationError("")
                }}
              />
              <label
                htmlFor="location-place"
                className="mb-1 block text-xs font-semibold uppercase tracking-wide text-light-muted dark:text-gray-300"
              >
                Place name (optional)
              </label>
              <input
                id="location-place"
                className={`mb-3 w-full rounded-lg border border-light-border dark:border-dark-border bg-transparent px-3 py-2 text-sm placeholder:text-light-muted dark:placeholder:text-gray-400 text-light-text dark:text-gray-100 ${FOCUS_RING}`}
                placeholder="Place name (optional)"
                value={placeName}
                onChange={event => setPlaceName(event.target.value)}
              />
              {locationError && (
                <p role="alert" className="mb-2 text-xs text-danger-ink dark:text-danger-soft">
                  {locationError}
                </p>
              )}
              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setLocationOpen(false)}
                  className={`rounded-lg px-4 py-2 text-sm text-light-muted hover:bg-light-secondary dark:text-gray-300 dark:hover:bg-white/5 ${FOCUS_RING}`}
                >
                  Cancel
                </button>
                <button
                  type="button"
                  onClick={async () => {
                    const lat = parseFloat(latInput)
                    const lng = parseFloat(lngInput)
                    if (isNaN(lat) || isNaN(lng)) {
                      setLocationError("Enter a valid latitude and longitude.")
                      return
                    }
                    setLocationSending(true)
                    setLocationError("")
                    try {
                      await SendLocation(chatId, lat, lng, placeName.trim())
                      setLocationOpen(false)
                    } catch (err) {
                      console.error("Send location failed:", err)
                      setLocationError("Location could not be sent. Please try again.")
                      addNotification("Location could not be sent. Please try again.", {
                        tone: "error",
                        durationMs: 5000,
                      })
                    } finally {
                      setLocationSending(false)
                    }
                  }}
                  disabled={
                    locationSending || isNaN(parseFloat(latInput)) || isNaN(parseFloat(lngInput))
                  }
                  aria-busy={locationSending}
                  className={`rounded-lg bg-green px-4 py-2 text-sm font-medium text-action-ink transition-colors hover:bg-green-hover disabled:cursor-not-allowed disabled:opacity-50 ${FOCUS_RING}`}
                >
                  {locationSending ? "Sending…" : "Send"}
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}
      {gifPickerOpen && (
        <GifPicker
          apiKey={giphyApiKey}
          onClose={() => setGifPickerOpen(false)}
          onPickFromFile={pickGifFromFile}
          onSelect={file => {
            setGifPickerOpen(false)
            if (onGifSelect) {
              onGifSelect(file)
            } else {
              // Hosts without onGifSelect still stage through the same path.
              onFileSelect({
                target: { files: [file] },
              } as unknown as React.ChangeEvent<HTMLInputElement>)
            }
          }}
        />
      )}
    </div>
  )
}
