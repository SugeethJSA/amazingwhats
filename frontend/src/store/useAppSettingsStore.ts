import { create } from "zustand"
import {
  GetSettings,
  SaveSettings,
} from "../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import { DEFAULT_EASES, THEME, applyThemeColors } from "../theme.config"
import { cacheTheme, normalizeTheme, readCachedTheme } from "../lib/theme"
import { useEaseStore } from "./useEaseStore"

/**
 * Internal-only key stamped into the persisted settings map after the one-time
 * Enter-is-send default migration has run. It is deliberately NOT part of
 * AppSettings and is never rendered as a user-facing setting or UI toggle.
 * The generic settings map (`{ [key: string]?: any }`) tolerates extra keys,
 * so this rides along in saved snapshots without changing the persisted
 * app-settings schema.
 */
const ENTER_IS_SEND_MIGRATED_KEY = "enterIsSendMigrated"

/** Ensures a failed marker write is logged at most once per session. */
let hasWarnedEnterIsSendMigration = false

interface AppSettingsStore extends AppSettings {
  loaded: boolean

  // Internal migration marker (see ENTER_IS_SEND_MIGRATED_KEY). Not an app
  // setting; kept on the store so it rides along in every saved snapshot and
  // the migration cannot re-run after a user later opts out.
  enterIsSendMigrated: boolean

  loadSettings: () => Promise<void>
  updateSetting: <K extends keyof AppSettings>(key: K, value: AppSettings[K]) => Promise<void>
  updateThemeColor: (group: keyof typeof THEME, label: string, value: string) => Promise<void>
  toggleTheme: () => Promise<void>

  // Local app lock. The plaintext PIN is never stored — only a random salt and
  // the salted SHA-256 hash of the PIN. Persisted through the same SaveSettings
  // path as every other setting.
  setAppLockPin: (pin: string) => Promise<void>
  setAppLockEnabled: (enabled: boolean) => Promise<void>
}

export interface AppSettings {
  // Theme
  theme: "light" | "dark"
  themeColors: typeof THEME
  eases: typeof DEFAULT_EASES

  // Privacy Settings
  readReceipts: boolean
  blockUnknown: boolean
  disableLinkPreviews: boolean

  // App lock (LOCAL device lock, frontend-only). The PIN itself is never
  // persisted — only a random salt and the salted hash below.
  /** Whether a PIN is required when returning to the app. */
  appLockEnabled: boolean
  /** Random hex salt used when deriving the PIN hash. Never a PIN. */
  appLockSalt: string
  /** Hex SHA-256 of `${salt}:${PIN}`. Never the plaintext PIN. */
  appLockHash: string

  // Notifications Settings
  messageNotifications: boolean
  showPreviews: boolean
  showReactionNotifications: boolean
  statusReactions: boolean
  callNotifications: boolean
  incomingCallSounds: boolean
  incomingSounds: boolean
  outgoingSounds: boolean

  // General Settings
  startAtLogin: boolean
  minimizeToTray: boolean
  /** Write a fresh app log file each start for Health > App log. Read at startup. */
  autoLogging: boolean
  language: string
  fontSize: string

  // Chats Settings
  spellCheck: boolean
  replaceTextWithEmojis: boolean
  enterIsSend: boolean

  // Integrations
  /** Optional user-supplied GIPHY beta API key. Empty = local GIF files only. */
  giphyApiKey: string

  // Account recovery
  /** Ask the phone for full history on the NEXT pairing, not existing sessions. */
  relinkWithFullHistory: boolean

  // Background mode
  /** Keep the app in the tray and start with no visible window. */
  runInBackground: boolean
}

const defaultSettings: AppSettings = {
  theme: "light",
  themeColors: THEME,
  eases: DEFAULT_EASES,
  readReceipts: true,
  blockUnknown: false,
  disableLinkPreviews: false,

  appLockEnabled: false,
  appLockSalt: "",
  appLockHash: "",

  messageNotifications: true,
  showPreviews: true,
  showReactionNotifications: true,
  statusReactions: true,
  callNotifications: true,
  incomingCallSounds: true,
  incomingSounds: true,
  outgoingSounds: true,

  startAtLogin: false,
  minimizeToTray: true,
  autoLogging: false,
  language: "English",
  fontSize: "100% (Default)",

  spellCheck: true,
  replaceTextWithEmojis: true,
  enterIsSend: true,

  giphyApiKey: "",
  relinkWithFullHistory: false,
  runInBackground: false,
}

function extractSettings(state: AppSettingsStore): AppSettings {
  const { loaded, ...settings } = state
  // NOTE: `settings` intentionally still contains the internal
  // `enterIsSendMigrated` marker. SaveSettings accepts a generic
  // `{ [key: string]?: any }` map and tolerates extra keys, and keeping the
  // marker in every saved snapshot is what makes the one-time migration
  // durable across later updateSetting / updateThemeColor / useEaseStore
  // writes. It is not part of AppSettings and is never surfaced in the UI.
  return settings
}

/** Accepts values such as "120%" or "100% (Default)" from the settings select. */
export function fontSizeToCss(value: string | undefined): string {
  const match = typeof value === "string" ? value.match(/(\d+(?:\.\d+)?)\s*%/) : null
  return match ? `${match[1]}%` : "100%"
}

function applyFontSize(value: string | undefined): void {
  document.documentElement.style.fontSize = fontSizeToCss(value)
}

// --- Local app-lock PIN helpers (Web Crypto, frontend only) ----------------
//
// Only a random salt and a salted SHA-256 digest are ever persisted. There is
// no backend binding and no plaintext PIN in the store, the settings file or
// any log. These are deliberately one-way: a lost PIN cannot be recovered
// from the saved hash, and this is NOT encryption of the app's data.

const PIN_SALT_BYTES = 16

function bytesToHex(bytes: Uint8Array): string {
  return Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("")
}

function requireSubtleCrypto(): SubtleCrypto {
  const subtle = globalThis.crypto?.subtle
  if (!subtle) throw new Error("Web Crypto is unavailable; the PIN cannot be secured")
  return subtle
}

/** Salted SHA-256 digest of a PIN, returned as lowercase hex. */
export async function hashPin(pin: string, salt: string): Promise<string> {
  const input = new TextEncoder().encode(`${salt}:${pin}`)
  const digest = await requireSubtleCrypto().digest("SHA-256", input)
  return bytesToHex(new Uint8Array(digest))
}

/** Create a fresh random salt and the matching PIN hash. */
export async function createPinRecord(pin: string): Promise<{ salt: string; hash: string }> {
  const cryptoObj = globalThis.crypto
  if (!cryptoObj || typeof cryptoObj.getRandomValues !== "function") {
    throw new Error("Secure random numbers are unavailable; the PIN cannot be secured")
  }
  const saltBytes = new Uint8Array(PIN_SALT_BYTES)
  cryptoObj.getRandomValues(saltBytes)
  const salt = bytesToHex(saltBytes)
  return { salt, hash: await hashPin(pin, salt) }
}

/** Constant-time-ish comparison of two equal-length hex digests. */
export async function verifyPin(pin: string, salt: string, hash: string): Promise<boolean> {
  if (!salt || !hash) return false
  try {
    const computed = await hashPin(pin, salt)
    if (computed.length !== hash.length) return false
    let mismatch = 0
    for (let i = 0; i < computed.length; i++) {
      mismatch |= computed.charCodeAt(i) ^ hash.charCodeAt(i)
    }
    return mismatch === 0
  } catch {
    // A missing Web Crypto implementation must fail closed, never open.
    return false
  }
}

export const useAppSettingsStore = create<AppSettingsStore>((set, get) => ({
  ...defaultSettings,
  loaded: false,
  enterIsSendMigrated: false,

  loadSettings: async () => {
    try {
      const saved = await GetSettings()
      const savedMap = (saved ?? {}) as Record<string, unknown>

      const merged = {
        ...defaultSettings,
        ...savedMap,
      }
      merged.theme = normalizeTheme(merged.theme)

      // App lock is only meaningful when a salt AND a hash actually exist.
      // Never trust a persisted `appLockEnabled: true` on its own: without a
      // verifiable PIN record it would either lock with no way in or (worse)
      // appear protected while nothing is checked. Fail closed to disabled.
      if (typeof merged.appLockSalt !== "string") merged.appLockSalt = ""
      if (typeof merged.appLockHash !== "string") merged.appLockHash = ""
      if (merged.appLockEnabled !== true || !merged.appLockSalt || !merged.appLockHash) {
        merged.appLockEnabled = false
      }

      // One-time migration: legacy profiles persisted an explicit
      // `enterIsSend: false` (the old default). Force the new WhatsApp-style
      // behaviour once, stamp the persisted snapshot with an internal marker,
      // and write back the raw saved map so every other value is preserved
      // byte-for-byte. The marker is best-effort: a failed write is logged at
      // most once and never breaks settings load; the corrected in-memory
      // value is kept regardless.
      const needsEnterIsSendMigration = savedMap[ENTER_IS_SEND_MIGRATED_KEY] !== true
      if (needsEnterIsSendMigration) {
        merged.enterIsSend = true

        SaveSettings({
          ...savedMap,
          enterIsSend: true,
          [ENTER_IS_SEND_MIGRATED_KEY]: true,
        }).catch(err => {
          if (!hasWarnedEnterIsSendMigration) {
            hasWarnedEnterIsSendMigration = true
            console.error("Failed to persist Enter-is-send migration marker:", err)
          }
        })
      }

      // Older builds shipped a black light-mode toggle knob (#000000) as the
      // default and persisted it into saved settings. Rewrite that stale
      // default to white so existing installs pick up the readable knob.
      const savedToggleCircle: string | undefined = merged.themeColors?.Button?.["toggle circle"]
      if (savedToggleCircle === "#000000") {
        merged.themeColors = {
          ...merged.themeColors,
          Button: { ...merged.themeColors.Button, "toggle circle": "#ffffff" },
        }
      }

      applyThemeColors(merged.themeColors)
      applyFontSize(merged.fontSize)
      useEaseStore.setState({ eases: merged.eases })
      cacheTheme(merged.theme)

      set({
        ...merged,
        loaded: true,
        // After a successful load the marker is always true: either it was
        // already present in the saved map, or we just stamped and persisted it.
        enterIsSendMigrated: true,
      })
    } catch (err) {
      // fallback to defaults, but keep the locally cached theme so a backend
      // failure does not flip a dark-mode user back to light
      applyThemeColors(defaultSettings.themeColors)
      applyFontSize(defaultSettings.fontSize)
      useEaseStore.setState({ eases: defaultSettings.eases })

      set({ theme: readCachedTheme(), loaded: true })
    }
  },

  updateSetting: async (key, value) => {
    const next = { ...get(), [key]: value } as AppSettingsStore
    if (key === "theme") {
      cacheTheme(next.theme)
    }
    if (key === "fontSize") {
      applyFontSize(next.fontSize)
    }
    set(next)
    // Awaiting matters: callers such as Log out reload the page immediately,
    // and a fire-and-forget save could lose the just-toggled value.
    try {
      await SaveSettings(extractSettings(next))
    } catch (err) {
      console.error("Failed to save setting:", err)
    }
  },

  setAppLockPin: async pin => {
    // Fail closed on validation; callers also validate, but the store must
    // never persist a non-PIN value as if it were a lock credential.
    if (!/^\d{4,8}$/.test(pin)) throw new Error("PIN must be 4 to 8 digits")
    const { salt, hash } = await createPinRecord(pin)
    const payload = {
      ...extractSettings(get()),
      appLockEnabled: true,
      appLockSalt: salt,
      appLockHash: hash,
    }
    // Persist first, commit to memory only on success: the UI can then report
    // an honest failure without leaving an unsaved "protected" state behind.
    await SaveSettings(payload)
    set({ appLockEnabled: true, appLockSalt: salt, appLockHash: hash })
  },

  setAppLockEnabled: async enabled => {
    const payload = { ...extractSettings(get()), appLockEnabled: enabled }
    if (enabled && (!get().appLockSalt || !get().appLockHash)) {
      throw new Error("Set a PIN before turning on App lock")
    }
    await SaveSettings(payload)
    set({ appLockEnabled: enabled })
  },

  toggleTheme: async () => {
    const theme = get().theme === "light" ? "dark" : "light"
    await get().updateSetting("theme", theme)
  },

  updateThemeColor: async (group, label, value) => {
    set(state => {
      const next = {
        ...state,
        themeColors: {
          ...state.themeColors,
          [group]: {
            ...state.themeColors[group],
            [label]: value,
          },
        },
      }

      // ⭐ apply to CSS
      applyThemeColors(next.themeColors)

      // ⭐ persist
      SaveSettings(extractSettings(next)).catch(console.error)

      return next
    })
  },
}))
