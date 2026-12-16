import { useEffect, useRef, useState } from "react"
import {
  GetLinkPreviewImage,
  GetLinkPreview,
} from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import { BrowserOpenURL } from "../../lib/wailsRuntime"
import { LRUCache } from "../../lib/lruCache"

export interface LinkPreviewData {
  url: string
  title: string
  description: string
  has_poster?: boolean
  thumbnail?: string
  /** Raw fields returned by FetchLinkPreview for the composer card. */
  image_url?: string
  site_name?: string
}

export interface LinkPreviewProps {
  messageId?: string
  preview?: LinkPreviewData | null
  /** Composer card: data comes straight from FetchLinkPreview, not from a
   *  stored message preview. Disables the stored-preview and poster fallbacks. */
  composer?: boolean
  /** Renders a dismiss button (composer mode only). */
  onDismiss?: () => void
}

const posterCache = new LRUCache<string, string>(48, 24 * 1024 * 1024, value => value.length)
const posterRequests = new Map<string, Promise<string>>()

function loadPosterOnce(messageId: string) {
  const existing = posterRequests.get(messageId)
  if (existing) return existing
  const request = GetLinkPreviewImage(messageId).finally(() => {
    if (posterRequests.get(messageId) === request) posterRequests.delete(messageId)
  })
  posterRequests.set(messageId, request)
  return request
}

// Renders a WhatsApp link-preview card. In message mode it reads the preview
// stored with a message; in composer mode it only displays the metadata it was
// given, so nothing is fetched or invented while the user is still typing.
export function LinkPreview({ messageId, preview, composer = false, onDismiss }: LinkPreviewProps) {
  const id = messageId ?? ""
  const [fallbackPreview, setFallbackPreview] = useState<LinkPreviewData | null>(null)
  const [poster, setPoster] = useState<string>(() => posterCache.get(id) ?? "")

  // Fallback: fetch preview data from backend when not embedded in the message.
  useEffect(() => {
    if (composer || preview || fallbackPreview) return
    GetLinkPreview(id)
      .then(data => {
        if (data?.url) setFallbackPreview(data)
      })
      .catch(() => {})
  }, [id, composer, preview, fallbackPreview])

  const resolved = preview || fallbackPreview
  const posterAreaRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (composer || !resolved?.has_poster || resolved.thumbnail || posterCache.has(id)) return
    const area = posterAreaRef.current
    if (!area) return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let started = false
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (!entry.isIntersecting || started) {
          if (timer && !started) clearTimeout(timer)
          return
        }
        timer = setTimeout(() => {
          started = true
          loadPosterOnce(id)
            .then(url => {
              if (!url) return
              posterCache.set(id, url)
              if (!cancelled) setPoster(url)
            })
            .catch(() => {})
        }, 200)
      },
      { rootMargin: "150px", threshold: 0.01 },
    )
    observer.observe(area)
    return () => {
      cancelled = true
      observer.disconnect()
      if (timer) clearTimeout(timer)
    }
  }, [id, composer, resolved?.has_poster, resolved?.thumbnail])

  if (!resolved) return null

  const image = resolved.image_url || resolved.thumbnail || poster
  const hasImageArea = !!(resolved.image_url || resolved.thumbnail || resolved.has_poster)

  let domain = ""
  try {
    domain = new URL(resolved.url).hostname.replace(/^www\./, "")
  } catch {
    /* ignore malformed URL */
  }
  const siteLabel = resolved.site_name || domain

  return (
    <div
      role={composer ? "group" : undefined}
      aria-label={composer ? "Link preview" : undefined}
      onClick={
        composer
          ? undefined
          : () => resolved.url && BrowserOpenURL(resolved.url).catch(console.error)
      }
      className={`max-w-72 overflow-hidden rounded-lg bg-black/10 dark:bg-dark-bg/25 ${composer ? "" : "mt-1 cursor-pointer"}`}
    >
      {/* Fixed height: an unconstrained image resizes the card (and the row)
          when it decodes, which shakes the virtualized list. */}
      {hasImageArea && (
        <div ref={posterAreaRef} className="w-full h-40 bg-black/20">
          {image && (
            <img
              src={image}
              alt=""
              className="w-full h-full object-cover"
              loading="lazy"
              decoding="async"
            />
          )}
        </div>
      )}
      <div className="flex items-start gap-2 p-2">
        <div className="min-w-0 flex-1">
          {resolved.title && (
            <div className="text-sm font-medium line-clamp-2 leading-snug">{resolved.title}</div>
          )}
          {resolved.description && (
            <div className="mt-0.5 text-xs opacity-70 line-clamp-2">{resolved.description}</div>
          )}
          {siteLabel && (
            <div className="mt-1 text-[10px] uppercase tracking-wide opacity-50">{siteLabel}</div>
          )}
        </div>
        {composer && onDismiss && (
          <button
            type="button"
            onClick={event => {
              event.stopPropagation()
              onDismiss()
            }}
            title="Dismiss link preview"
            aria-label="Dismiss link preview"
            className="-mr-1 -mt-1 shrink-0 rounded p-1 text-light-muted transition-colors hover:bg-black/10 hover:text-light-text dark:hover:bg-white/10 dark:hover:text-dark-text focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--color-focus-ring)"
          >
            <svg
              viewBox="0 0 24 24"
              width="14"
              height="14"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              aria-hidden="true"
            >
              <path d="M6 6l12 12M18 6L6 18" />
            </svg>
          </button>
        )}
      </div>
    </div>
  )
}
