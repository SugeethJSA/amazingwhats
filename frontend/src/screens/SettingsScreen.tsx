import { useEffect, useState, useCallback, useRef } from "react"
import type { ReactNode } from "react"
import clsx from "clsx"
import {
  GetProfile,
  GetSelfAvatar,
} from "../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import * as api from "../../bindings/github.com/lugvitc/amazingwhats/api/models.js"
import GeneralSettingsScreen from "./settingscreens/GeneralSettingsScreen"
import AccountSettingsScreen from "./settingscreens/AccountSettingsScreen"
import BusinessSettingsScreen from "./settingscreens/BusinessSettingsScreen"
import PrivacySettingsScreen from "./settingscreens/PrivacySettingsScreen"
import ChatsSettingsScreen from "./settingscreens/ChatsSettingsScreen"
import NotificationsSettingsScreen from "./settingscreens/NotificationsSettingsScreen"
import KeyBoardShortCuts from "./settingscreens/KeyBoardShortCuts"
import HelpAndFeedback from "./settingscreens/HelpAndFeedback"
import LogOut from "./settingscreens/LogOut"
import AdvancedScreen from "./settingscreens/AdvancedScreen"
import { useSelfAvatarStore } from "../store/useSelfAvatarStore.ts"
import { useUIStore } from "../store/useUIStore"
import {
  AccountIcon,
  BackIcon,
  BellIcon,
  ChatIcon,
  DotsIcon,
  HelpIcon,
  KeyboardIcon,
  LockIcon,
  LogoutIcon,
  SearchIcon,
  SettingsIcon,
  UserIcon,
} from "../assets/svgs/settings_icons"

type SettingsCategory =
  | "general"
  | "account"
  | "business"
  | "privacy"
  | "chats"
  | "notifications"
  | "shortcuts"
  | "help"
  | "logout"
  | "advanced"

interface SettingsItem {
  id: SettingsCategory
  label: string
  description?: string
  icon: ReactNode
  screen: ReactNode
  danger?: boolean
}

const settingsItems: SettingsItem[] = [
  {
    id: "general",
    label: "General",
    description: "Startup and Close",
    icon: <SettingsIcon className="w-5 h-5" />,
    screen: <GeneralSettingsScreen />,
  },
  {
    id: "account",
    label: "Account",
    description: "Security notifications, account info",
    icon: <AccountIcon />,
    screen: null,
  },
  {
    id: "business",
    label: "Business profile",
    description: "Business info and opening hours",
    icon: <UserIcon />,
    screen: <BusinessSettingsScreen />,
  },
  {
    id: "privacy",
    label: "Privacy",
    description: "Blocked contacts, disappearing messages",
    icon: <LockIcon />,
    screen: <PrivacySettingsScreen />,
  },
  {
    id: "chats",
    label: "Chats",
    description: "Theme, wallpaper, chat settings",
    icon: <ChatIcon />,
    screen: <ChatsSettingsScreen />,
  },
  {
    id: "notifications",
    label: "Notifications",
    description: "Messages, groups, sounds",
    icon: <BellIcon />,
    screen: <NotificationsSettingsScreen />,
  },
  {
    id: "shortcuts",
    label: "Keyboard shortcuts",
    description: "Quick actions",
    icon: <KeyboardIcon />,
    screen: <KeyBoardShortCuts />,
  },
  {
    id: "help",
    label: "Help and feedback",
    description: "Help centre, contact us, privacy policy",
    icon: <HelpIcon />,
    screen: <HelpAndFeedback />,
  },
  {
    id: "advanced",
    label: "Advanced",
    description: "CSS & JS editor, Developer options",
    icon: <DotsIcon />,
    screen: <AdvancedScreen />,
  },
  {
    id: "logout",
    label: "Log out",
    danger: true,
    icon: <LogoutIcon />,
    screen: <LogOut />,
  },
]

/** Genuine sections for the settings list: related categories sit together. */
const SETTINGS_GROUPS: { label: string; ids: SettingsCategory[] }[] = [
  { label: "Preferences", ids: ["general", "chats", "notifications", "shortcuts"] },
  { label: "Account and privacy", ids: ["account", "business", "privacy"] },
  { label: "Help and tools", ids: ["help", "advanced"] },
  { label: "Session", ids: ["logout"] },
]

export function SettingsScreen({ onBack }: { onBack: () => void }) {
  // A Profile / Ctrl+Alt+P navigation can be dispatched before this lazy
  // screen mounts, so the window listener below would miss it. Read the
  // store-held intent during the first render instead.
  const [selectedCategory, setSelectedCategory] = useState<SettingsCategory | null>(() => {
    const intent = useUIStore.getState().settingsCategoryIntent
    return intent === "account" || intent === "privacy" ? (intent as SettingsCategory) : null
  })
  const [searchTerm, setSearchTerm] = useState("")
  const [profile, setProfile] = useState<api.Contact | null>(null)
  const [nestedScreen, setNestedScreen] = useState<ReactNode | null>(null)
  // Below `md` the fixed-width sidebar cannot coexist with the 64px rail, so
  // it becomes an on-demand sheet instead of stealing the content pane.
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const mobileNavRef = useRef<HTMLDivElement | null>(null)
  const mobileNavTriggerRef = useRef<HTMLButtonElement | null>(null)
  const selfAvatar = useSelfAvatarStore(s => s.selfAvatar)
  const setSelfAvatar = useSelfAvatarStore(s => s.setSelfAvatar)
  const settingsCategoryIntent = useUIStore(s => s.settingsCategoryIntent)
  const setSettingsCategoryIntent = useUIStore(s => s.setSettingsCategoryIntent)

  const loadAvatar = useCallback(async () => {
    try {
      const avatarURL = await GetSelfAvatar(false)
      setSelfAvatar(avatarURL)
    } catch (err) {
      console.error("Self avatar load failed:", err)
    }
  }, [setSelfAvatar])

  useEffect(() => {
    GetProfile("").then(setProfile)
    loadAvatar()
  }, [loadAvatar])

  // Consume the navigation intent whenever it changes, not only on mount:
  // clicking Profile while Settings is already mounted must not leave a stale
  // intent that re-selects Account on a later plain Settings navigation.
  useEffect(() => {
    if (!settingsCategoryIntent) return
    if (settingsCategoryIntent === "account" || settingsCategoryIntent === "privacy") {
      setSelectedCategory(settingsCategoryIntent as SettingsCategory)
      setMobileNavOpen(false)
    }
    setSettingsCategoryIntent(null)
  }, [settingsCategoryIntent, setSettingsCategoryIntent])

  // "Profile and About" (Ctrl+Alt+P) opens settings directly on the Account
  // category. The event is dispatched by the App-level shortcut handler.
  useEffect(() => {
    const onOpenCategory = (e: Event) => {
      const category = (e as CustomEvent<string>).detail
      if (category === "account" || category === "privacy") {
        setSelectedCategory(category as SettingsCategory)
        setMobileNavOpen(false)
      }
    }
    window.addEventListener("wa:open-settings-category", onOpenCategory)
    return () => window.removeEventListener("wa:open-settings-category", onOpenCategory)
  }, [])

  // The narrow-window category sheet is modal: move focus inside, keep Tab
  // inside, and Escape dismisses it without changing the selected category.
  useEffect(() => {
    if (!mobileNavOpen) return
    const dialog = mobileNavRef.current
    const target = dialog?.querySelector<HTMLElement>("input, button") ?? dialog
    target?.focus()
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault()
        e.stopPropagation()
        setMobileNavOpen(false)
        return
      }
      if (e.key !== "Tab" || !dialog) return
      const focusable = Array.from(
        dialog.querySelectorAll<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), [href], [tabindex]:not([tabindex="-1"])',
        ),
      )
      if (focusable.length === 0) return
      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      if (e.shiftKey && document.activeElement === first) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault()
        first.focus()
      } else if (!dialog.contains(document.activeElement)) {
        e.preventDefault()
        first.focus()
      }
    }
    document.addEventListener("keydown", onKeyDown, true)
    return () => {
      document.removeEventListener("keydown", onKeyDown, true)
      mobileNavTriggerRef.current?.focus()
    }
  }, [mobileNavOpen])

  const handleNavigate = (anchor: ReactNode) => {
    setNestedScreen(anchor)
  }

  const renderContent = () => {
    if (!selectedCategory) {
      return (
        <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 px-8 text-center">
          <div className="flex h-20 w-20 items-center justify-center rounded-3xl bg-green/10 text-green shadow-[0_0_40px_rgba(33,192,99,0.15)]">
            <SettingsIcon className="w-10 h-10" />
          </div>
          <div>
            <h2 className="text-xl font-semibold tracking-tight text-light-text dark:text-dark-text">
              Settings
            </h2>
            <p className="mt-1 text-sm text-light-muted dark:text-dark-muted">
              Select a category to get started
            </p>
          </div>
        </div>
      )
    }

    if (nestedScreen) {
      return (
        <div className="min-h-0 w-full max-w-3xl flex-1 overflow-y-auto px-6 py-6 lg:px-10">
          <button
            onClick={() => setNestedScreen(null)}
            className="mb-5 inline-flex min-h-9 items-center gap-2 rounded-xl px-3 py-2 text-[13px] font-medium text-light-muted transition-colors hover:bg-black/[0.04] hover:text-light-text dark:text-dark-muted dark:hover:bg-white/[0.06] dark:hover:text-dark-text"
          >
            <ChevronBack />
            Back
          </button>
          <div className="animate-slide-in-right">{nestedScreen}</div>
        </div>
      )
    }

    const currentItem = settingsItems.find(i => i.id === selectedCategory)

    return (
      <div className="min-h-0 w-full flex-1 overflow-y-auto px-6 py-6 lg:px-10">
        <div className="mx-auto max-w-3xl animate-slide-in-right">
          <h2 className="mb-6 text-2xl font-semibold tracking-tight text-light-text dark:text-dark-text">
            {currentItem?.label}
          </h2>
          <div className={clsx(!currentItem?.danger && "max-w-2xl")}>
            {selectedCategory === "account" ? (
              <AccountSettingsScreen onNavigate={handleNavigate} />
            ) : (
              currentItem?.screen
            )}
          </div>
        </div>
      </div>
    )
  }

  const filteredItems = settingsItems.filter(item =>
    item.label.toLowerCase().includes(searchTerm.toLowerCase()),
  )

  const selectCategory = (category: SettingsCategory) => {
    setSelectedCategory(category)
    // On narrow windows the sheet must get out of the way so the chosen
    // category is actually visible. Harmless on desktop (no sheet is open).
    setMobileNavOpen(false)
  }

  return (
    <div className="flex h-screen overflow-hidden bg-light-secondary dark:bg-dark-bg">
      <Sidebar
        searchTerm={searchTerm}
        onSearchChange={setSearchTerm}
        profile={profile}
        avatar={selfAvatar}
        items={filteredItems}
        selectedCategory={selectedCategory}
        onSelectCategory={selectCategory}
        onBack={onBack}
        className="hidden w-[380px] md:flex"
      />
      <div className="flex min-h-0 min-w-0 flex-1 flex-col bg-light-secondary dark:bg-dark-secondary">
        {/* Below `md` there is no sidebar. This bar keeps both navigation
            entry points (Chats and categories) while the content takes the
            full width left over after the app's 64px rail. */}
        <div className="flex min-h-11 shrink-0 items-center gap-2 border-b border-black/[0.06] bg-light-bg px-3 py-2 dark:border-white/[0.08] dark:bg-dark-bg md:hidden">
          <button
            onClick={onBack}
            aria-label="Back to chats"
            title="Back to chats"
            className="rounded-xl p-2 text-light-muted transition-colors hover:bg-black/[0.05] hover:text-light-text dark:text-dark-muted dark:hover:bg-white/[0.07] dark:hover:text-dark-text"
          >
            <BackIcon />
          </button>
          <button
            ref={mobileNavTriggerRef}
            onClick={() => setMobileNavOpen(true)}
            aria-label="Open settings categories"
            className="flex min-h-9 min-w-0 flex-1 items-center gap-2 rounded-xl px-2 text-left transition-colors hover:bg-black/[0.04] dark:hover:bg-white/[0.06]"
          >
            <SettingsIcon className="h-5 w-5 shrink-0 text-light-muted dark:text-dark-muted" />
            <span className="truncate text-sm font-semibold text-light-text dark:text-dark-text">
              {settingsItems.find(i => i.id === selectedCategory)?.label ?? "Settings"}
            </span>
            <span className="ml-auto shrink-0 text-[12px] text-light-muted dark:text-dark-muted">
              Categories
            </span>
          </button>
        </div>
        {renderContent()}
      </div>

      {mobileNavOpen && (
        <div
          ref={mobileNavRef}
          role="dialog"
          aria-modal="true"
          aria-label="Settings categories"
          className="fixed inset-0 z-50 flex md:hidden"
        >
          <div
            className="absolute inset-0 bg-black/50"
            onClick={() => setMobileNavOpen(false)}
            aria-hidden="true"
          />
          <div className="relative flex h-full w-[min(380px,85vw)] max-w-full shadow-2xl">
            <Sidebar
              searchTerm={searchTerm}
              onSearchChange={setSearchTerm}
              profile={profile}
              avatar={selfAvatar}
              items={filteredItems}
              selectedCategory={selectedCategory}
              onSelectCategory={selectCategory}
              onBack={onBack}
              onClose={() => setMobileNavOpen(false)}
              className="flex h-full w-full"
            />
          </div>
        </div>
      )}
    </div>
  )
}

function ChevronBack() {
  return (
    <svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor">
      <path d="M15.41 7.41 14 6l-6 6 6 6 1.41-1.41L10.83 12z" />
    </svg>
  )
}

function Sidebar({
  searchTerm,
  onSearchChange,
  profile,
  avatar,
  items,
  selectedCategory,
  onSelectCategory,
  onBack,
  onClose,
  className,
}: {
  searchTerm: string
  onSearchChange: (value: string) => void
  profile: api.Contact | null
  avatar?: string | null
  items: SettingsItem[]
  selectedCategory: SettingsCategory | null
  onSelectCategory: (category: SettingsCategory) => void
  onBack: () => void
  onClose?: () => void
  className?: string
}) {
  return (
    <div
      className={clsx(
        "shrink-0 flex-col border-r border-black/[0.06] bg-light-bg dark:border-white/[0.08] dark:bg-dark-bg",
        className ?? "flex w-[380px]",
      )}
    >
      <div className="px-4 pb-3 pt-5">
        <div className="mb-4 flex items-center gap-2">
          <button
            onClick={onBack}
            aria-label="Back to chats"
            className="rounded-xl p-2 text-light-muted transition-colors hover:bg-black/[0.05] hover:text-light-text dark:text-dark-muted dark:hover:bg-white/[0.07] dark:hover:text-dark-text"
            title="Back to chats"
          >
            <BackIcon />
          </button>
          <h1 className="text-lg font-semibold tracking-tight text-light-text dark:text-dark-text">
            Settings
          </h1>
          {onClose && (
            <button
              onClick={onClose}
              aria-label="Close categories"
              title="Close categories"
              className="ml-auto rounded-xl p-2 text-light-muted transition-colors hover:bg-black/[0.05] hover:text-light-text dark:text-dark-muted dark:hover:bg-white/[0.07] dark:hover:text-dark-text"
            >
              <svg
                viewBox="0 0 24 24"
                width="18"
                height="18"
                fill="currentColor"
                aria-hidden="true"
              >
                <path d="M19 6.41 17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z" />
              </svg>
            </button>
          )}
        </div>
        <div className="group flex items-center gap-2.5 rounded-xl bg-light-secondary px-3 py-2 transition-colors dark:bg-dark-tertiary">
          <SearchIcon className="h-4 w-4 shrink-0 text-light-muted dark:text-dark-muted" />
          <input
            type="text"
            aria-label="Search settings"
            placeholder="Search settings"
            className={clsx(
              "w-full bg-transparent text-sm text-light-text placeholder:text-light-muted dark:text-dark-text dark:placeholder:text-dark-muted",
            )}
            value={searchTerm}
            onChange={e => onSearchChange(e.target.value)}
          />
          {searchTerm && (
            <button
              onClick={() => onSearchChange("")}
              aria-label="Clear search"
              className="rounded-md p-0.5 text-light-muted transition-colors hover:text-light-text dark:text-dark-muted dark:hover:text-dark-text"
              title="Clear search"
            >
              <svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor">
                <path d="M19 6.41 17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z" />
              </svg>
            </button>
          )}
        </div>
      </div>

      <ProfileCard profile={profile} avatar={avatar} />

      <div className="mt-1 flex-1 overflow-y-auto pb-3">
        {items.length === 0 ? (
          <p className="px-5 py-6 text-center text-sm text-light-muted dark:text-dark-muted">
            No settings match "{searchTerm}"
          </p>
        ) : (
          SETTINGS_GROUPS.map(group => {
            const groupItems = items.filter(item => group.ids.includes(item.id))
            if (groupItems.length === 0) return null
            const headingId = `settings-group-${group.label.replace(/\s+/g, "-").toLowerCase()}`
            return (
              <section key={group.label} aria-labelledby={headingId} className="mb-2 last:mb-0">
                <h2
                  id={headingId}
                  className="px-5 pb-1 pt-2 text-[13px] font-semibold text-light-muted dark:text-dark-muted"
                >
                  {group.label}
                </h2>
                {groupItems.map((item: SettingsItem) => (
                  <SettingsMenuItem
                    key={item.id}
                    item={item}
                    isSelected={selectedCategory === item.id}
                    onClick={() => onSelectCategory(item.id)}
                  />
                ))}
              </section>
            )
          })
        )}
      </div>
    </div>
  )
}

function ProfileCard({ profile, avatar }: { profile: api.Contact | null; avatar?: string | null }) {
  const avatarSrc = avatar || profile?.avatar_url || null
  return (
    <div className="mx-3 mb-1 overflow-hidden rounded-2xl border border-black/[0.06] bg-light-bg transition-all hover:shadow-md dark:border-white/[0.08] dark:bg-dark-secondary">
      <div className="h-14 w-full bg-black/[0.03] dark:bg-white/[0.04]" />
      <div className="-mt-8 flex items-end gap-3 px-4 pb-3.5">
        <div className="h-16 w-16 shrink-0 overflow-hidden rounded-full bg-light-tertiary ring-4 ring-white dark:bg-dark-elevated dark:ring-dark-secondary">
          {avatarSrc ? (
            <img
              src={avatarSrc}
              alt="Profile"
              className="h-full w-full object-cover"
              loading="lazy"
              decoding="async"
            />
          ) : (
            <UserIcon />
          )}
        </div>
        <div className="min-w-0 pb-0.5">
          <div className="truncate text-sm font-semibold text-light-text dark:text-dark-text">
            {profile?.push_name || "Your Name"}
          </div>
          <div className="truncate text-[12px] text-light-muted dark:text-dark-muted">
            {profile?.phno}
          </div>
        </div>
      </div>
    </div>
  )
}

function SettingsMenuItem({
  item,
  isSelected,
  onClick,
}: {
  item: SettingsItem
  isSelected: boolean
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-current={isSelected ? "page" : undefined}
      onClick={onClick}
      className={clsx(
        "mx-2 my-0.5 flex w-[calc(100%-1rem)] cursor-pointer items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors duration-150",
        isSelected ? "bg-green/10" : "hover:bg-black/[0.03] dark:hover:bg-white/[0.05]",
      )}
    >
      <div
        className={clsx(
          "flex h-10 w-10 shrink-0 items-center justify-center rounded-xl transition-colors",
          item.danger
            ? "bg-danger-tint text-danger-ink dark:text-danger-soft"
            : isSelected
              ? "bg-green/15 text-green-deep dark:text-green-light"
              : "bg-black/[0.04] text-light-muted dark:bg-white/[0.06] dark:text-dark-muted",
        )}
      >
        {item.icon}
      </div>
      <div className="min-w-0 flex-1">
        <div
          className={clsx(
            "truncate text-sm font-medium",
            item.danger
              ? "text-danger-ink dark:text-danger-soft"
              : isSelected
                ? "text-green-deep dark:text-green-light"
                : "text-light-text dark:text-dark-text",
          )}
        >
          {item.label}
        </div>
        {item.description && (
          <div className="truncate text-[12px] text-light-muted dark:text-dark-muted">
            {item.description}
          </div>
        )}
      </div>
      {isSelected && (
        <span className="h-2 w-2 shrink-0 rounded-full bg-green shadow-[0_0_8px_rgba(33,192,99,0.6)]" />
      )}
    </button>
  )
}
