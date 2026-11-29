import { useCallback, useEffect, useRef, useState } from "react"
import {
  GetPrivacySettings,
  SetPrivacySetting,
  GetStatusPrivacy,
  GetBlockList,
  SetStatusPrivacy,
  GetDisappearingTimerDefault,
  SetDisappearingTimerDefault,
  GetSettings,
  SaveSettings,
} from "../../../bindings/github.com/lugvitc/amazingwhats/api/api.js"
import {
  RowList,
  SettingRow,
  SelectMenu,
  SettingsSection,
  ActionButton,
  SwitchRow,
  TextField,
  StatusBanner,
} from "../../components/settings/ui-kit"
import { useAppSettingsStore } from "../../store/useAppSettingsStore"

interface Setting {
  key: string
  label: string
  description: string
  options: { value: string; label: string }[]
}

/** Render excluded contacts as phone numbers rather than raw JIDs. */
function jidToPhone(jid: string): string {
  const raw = jid.split("@")[0].split(":")[0]
  const digits = raw.replace(/\D/g, "")
  // Only phone-number JIDs get a "+"; LIDs and other identifiers are shown
  // as-is rather than being falsely presented as phone numbers.
  return digits && /^\d+$/.test(raw) ? `+${digits}` : raw || jid
}

// D-TIMER-001: the four standard account-default values, kept as strings so
// they can feed SelectMenu<string> directly.
const TIMER_OPTIONS = [
  { value: "0", label: "Off" },
  { value: "86400", label: "24 hours" },
  { value: "604800", label: "7 days" },
  { value: "7776000", label: "90 days" },
]
const STANDARD_TIMER_SECONDS = new Set(TIMER_OPTIONS.map(o => Number(o.value)))

/** Humanize a REAL server value; never substitute a guessed one. */
function formatTimerSeconds(seconds: number): string {
  const standard = TIMER_OPTIONS.find(o => Number(o.value) === seconds)
  if (standard) return standard.label
  if (!Number.isFinite(seconds)) return `Unknown value (${seconds})`
  if (seconds <= 0) return `Unknown value (${seconds})`
  const unit = (n: number, name: string) => `${n} ${name}${n === 1 ? "" : "s"}`
  if (seconds % 86400 === 0) return unit(seconds / 86400, "day")
  if (seconds % 3600 === 0) return unit(seconds / 3600, "hour")
  if (seconds % 60 === 0) return unit(seconds / 60, "minute")
  return unit(seconds, "second")
}

const SETTINGS: Setting[] = [
  {
    key: "last",
    label: "Last seen & online",
    description: "Who can see your last seen time and online status.",
    options: [
      { value: "all", label: "Everyone" },
      { value: "contacts", label: "My contacts" },
      { value: "contact_blacklist", label: "My contacts except…" },
      { value: "none", label: "Nobody" },
    ],
  },
  {
    key: "profile",
    label: "Profile photo",
    description: "Who can see your profile photo.",
    options: [
      { value: "all", label: "Everyone" },
      { value: "contacts", label: "My contacts" },
      { value: "contact_blacklist", label: "My contacts except…" },
      { value: "none", label: "Nobody" },
    ],
  },
  {
    key: "status",
    label: "About",
    description: "Who can see your about information.",
    options: [
      { value: "all", label: "Everyone" },
      { value: "contacts", label: "My contacts" },
      { value: "contact_blacklist", label: "My contacts except…" },
      { value: "none", label: "Nobody" },
    ],
  },
  {
    key: "groupadd",
    label: "Groups",
    description: "Who can add you to groups.",
    options: [
      { value: "all", label: "Everyone" },
      { value: "contacts", label: "My contacts" },
      { value: "contact_blacklist", label: "My contacts except…" },
    ],
  },
  {
    key: "readreceipts",
    label: "Read receipts",
    description:
      "Who can see when you read their messages. Read receipts are always sent for group chats.",
    options: [
      { value: "all", label: "Everyone" },
      { value: "none", label: "Nobody" },
    ],
  },
  {
    key: "online",
    label: "Online status",
    description: "Who can see when you are online.",
    // whatsmeow: valid values are only "all" and "match_last_seen".
    options: [
      { value: "all", label: "Everyone" },
      { value: "match_last_seen", label: "Same as last seen" },
    ],
  },
  {
    key: "calladd",
    label: "Calls",
    description: "Who can call you.",
    // whatsmeow: valid values are only "all" and "known".
    options: [
      { value: "all", label: "Everyone" },
      { value: "known", label: "Known contacts" },
    ],
  },
]

const PrivacySettingsScreen = () => {
  const [values, setValues] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState("")
  const [statusBlacklist, setStatusBlacklist] = useState<string[]>([])
  const [blockedCount, setBlockedCount] = useState(0)

  // D-TIMER-001: the timer's state is independent of the other privacy rows so
  // an unreadable account default is never reported as a privacy-settings error.
  const [timerSeconds, setTimerSeconds] = useState<number | null>(null)
  const [timerReadLoading, setTimerReadLoading] = useState(true)
  const [timerReadError, setTimerReadError] = useState("")
  const [timerBusy, setTimerBusy] = useState(false)
  const [timerStatus, setTimerStatus] = useState<{
    tone: "success" | "error"
    text: string
  } | null>(null)

  // D-PRIVACYDEFENSE-001: HyperMeow exposes ONE account-level "defense" setting
  // that covers both blocking unknown-account messages and hiding the IP in
  // calls. There is no separate key for either, so both rows below share this
  // single busy flag, status message and server value.
  const [defenseBusy, setDefenseBusy] = useState(false)
  const [defenseStatus, setDefenseStatus] = useState<{
    tone: "success" | "error"
    text: string
  } | null>(null)

  // D-APPLOCK-001: local device lock. Only a salted hash is persisted; the
  // plaintext PIN is never stored, rendered back, or logged.
  const appLockEnabled = useAppSettingsStore(state => state.appLockEnabled)
  const appLockHash = useAppSettingsStore(state => state.appLockHash)
  const setAppLockEnabled = useAppSettingsStore(state => state.setAppLockEnabled)
  const setAppLockPin = useAppSettingsStore(state => state.setAppLockPin)

  // D-LINKPREVTOGGLE-001: local, client-side link-preview control. The value
  // comes from the same persisted AppSettings map used by the composer.
  const disableLinkPreviews = useAppSettingsStore(state => state.disableLinkPreviews)
  const updateSetting = useAppSettingsStore(state => state.updateSetting)
  const [linkPreviewBusy, setLinkPreviewBusy] = useState(false)
  const [linkPreviewStatus, setLinkPreviewStatus] = useState<{
    tone: "success" | "error"
    text: string
  } | null>(null)

  const [pinFormOpen, setPinFormOpen] = useState(false)
  const [pin, setPin] = useState("")
  const [pinConfirm, setPinConfirm] = useState("")
  const [pinBusy, setPinBusy] = useState(false)
  const [pinStatus, setPinStatus] = useState<{
    tone: "success" | "error" | "info"
    text: string
  } | null>(null)
  const pinFormRef = useRef<HTMLDivElement | null>(null)

  // Moving focus into the PIN form is the only action we take when a user
  // enables the lock without a PIN yet — no silent "protected" state.
  useEffect(() => {
    if (pinFormOpen) pinFormRef.current?.querySelector<HTMLInputElement>("input")?.focus()
  }, [pinFormOpen])

  /** Read the real account default. A null result means "no trustworthy value". */
  const loadTimerDefault = useCallback(async (isCancelled?: () => boolean) => {
    setTimerReadLoading(true)
    setTimerReadError("")
    try {
      const seconds = await GetDisappearingTimerDefault()
      if (!isCancelled?.()) {
        setTimerSeconds(seconds)
        return seconds
      }
    } catch (err) {
      if (!isCancelled?.()) {
        console.error("Failed to read the default message timer:", err)
        setTimerSeconds(null)
        setTimerReadError("Couldn't read the current default from the server")
      }
    } finally {
      if (!isCancelled?.()) setTimerReadLoading(false)
    }
    return null
  }, [])

  useEffect(() => {
    let cancelled = false
    GetPrivacySettings()
      .then(res => {
        if (cancelled) return
        setValues({
          last: res.last_seen,
          profile: res.profile,
          status: res.status,
          groupadd: res.group_add,
          readreceipts: res.read_receipts,
          online: res.online,
          calladd: res.call_add,
          defense: res.defense,
        })
      })
      .catch(err => {
        console.error("Failed to load privacy settings:", err)
        setError("Failed to load privacy settings")
      })
      .finally(() => !cancelled && setLoading(false))

    GetBlockList()
      .then(entries => {
        if (!cancelled) setBlockedCount(entries.length)
      })
      .catch(() => {})

    GetStatusPrivacy()
      .then(entries => {
        if (cancelled) return
        for (const e of entries) {
          // StatusPrivacy.Type is "contacts" | "blacklist" | "whitelist"
          // (whatsmeow), not the "contact_blacklist" privacy-setting value.
          if (e.type === "blacklist") {
            setStatusBlacklist(e.jids || [])
          }
        }
      })
      .catch(() => {})

    // The account default is read from the server on mount, not assumed.
    loadTimerDefault(() => cancelled)

    return () => {
      cancelled = true
    }
  }, [loadTimerDefault])

  const handleChange = async (key: string, value: string) => {
    setBusy(key)
    setError("")
    try {
      if (key === "status") {
        await SetStatusPrivacy(value)
      } else {
        await SetPrivacySetting(key, value)
      }
      setValues(prev => ({ ...prev, [key]: value }))
    } catch (err) {
      console.error(`Failed to set ${key}:`, err)
      setError(`Failed to update ${key}`)
    } finally {
      setBusy(null)
    }
  }

  const handleTimerRefresh = () => {
    setTimerStatus(null)
    void loadTimerDefault()
  }

  const handleTimerChange = async (value: string) => {
    if (!value) return // the "Choose…" placeholder is not a real selection
    const seconds = Number(value)
    if (!Number.isFinite(seconds)) return
    setTimerStatus(null)
    setTimerBusy(true)
    try {
      await SetDisappearingTimerDefault(seconds)
      // Read-after-write: a local choice is never shown as the current value.
      // Only a fresh server read may update what the row displays, so a failed
      // save or a failed confirmation cannot leave a guessed number on screen.
      const confirmed = await loadTimerDefault()
      setTimerStatus(
        confirmed === null
          ? {
              tone: "error",
              text: "Saved, but the server value could not be re-read. Use Refresh to confirm.",
            }
          : {
              tone: "success",
              text: `Saved. Server now reports: ${formatTimerSeconds(confirmed)}`,
            },
      )
    } catch (err) {
      console.error("Failed to set the default message timer:", err)
      setTimerStatus({
        tone: "error",
        text: "Couldn't save the default timer. The value shown is the last server reading.",
      })
    } finally {
      setTimerBusy(false)
    }
  }

  // D-LINKPREVTOGGLE-001: a real toggle backed by the persisted
  // `disableLinkPreviews` setting. The generic updateSetting() applies the
  // in-memory value but swallows save errors, so the backend SaveSettings
  // binding is called first with an explicit payload to get an honest
  // success/error. Only a successful write updates the store — a failed write
  // never leaves a false "off" state on screen.
  const handleLinkPreviewToggle = async () => {
    const desired = !disableLinkPreviews
    setLinkPreviewStatus(null)
    setLinkPreviewBusy(true)
    try {
      const persisted = ((await GetSettings()) ?? {}) as Record<string, unknown>
      await SaveSettings({ ...persisted, disableLinkPreviews: desired })
      await updateSetting("disableLinkPreviews", desired)
      setLinkPreviewStatus({
        tone: "success",
        text: desired ? "Link previews turned off." : "Link previews turned on.",
      })
    } catch (err) {
      console.error("Failed to change link previews:", err)
      setLinkPreviewStatus({
        tone: "error",
        text: `Couldn't save that change. Link previews are still ${disableLinkPreviews ? "off" : "on"}.`,
      })
    } finally {
      setLinkPreviewBusy(false)
    }
  }

  // D-APPLOCK-001: turning the lock on requires a real, saved PIN hash. Turning
  // it off keeps the hash so re-enabling is instant; the PIN itself is cleared
  // from state after every successful save. No fabricated "secured" claim.
  const handleAppLockToggle = async () => {
    setPinStatus(null)
    if (!appLockEnabled && !appLockHash) {
      setPinFormOpen(true)
      setPinStatus({
        tone: "info",
        text: "Set a 4–8 digit PIN first to turn on App lock.",
      })
      return
    }
    setPinBusy(true)
    try {
      await setAppLockEnabled(!appLockEnabled)
      setPinStatus({
        tone: "success",
        text: appLockEnabled ? "App lock turned off." : "App lock turned on.",
      })
    } catch (err) {
      console.error("Failed to change App lock:", err)
      setPinStatus({
        tone: "error",
        text: `Couldn't save that change. App lock is still ${appLockEnabled ? "on" : "off"}.`,
      })
    } finally {
      setPinBusy(false)
    }
  }

  const handleSavePin = async () => {
    setPinStatus(null)
    if (!/^\d{4,8}$/.test(pin)) {
      setPinStatus({ tone: "error", text: "PIN must be 4 to 8 digits." })
      return
    }
    if (pin !== pinConfirm) {
      setPinStatus({ tone: "error", text: "The two PINs don't match." })
      return
    }
    setPinBusy(true)
    const hadPin = Boolean(appLockHash)
    try {
      await setAppLockPin(pin)
      setPin("")
      setPinConfirm("")
      setPinFormOpen(false)
      setPinStatus({
        tone: "success",
        text: hadPin ? "PIN changed. App lock is on." : "PIN saved. App lock is on.",
      })
    } catch (err) {
      console.error("Failed to save App lock PIN:", err)
      setPinStatus({
        tone: "error",
        text: "Couldn't save the PIN. Nothing was changed.",
      })
    } finally {
      setPinBusy(false)
    }
  }

  // D-TIMER-001: GetDisappearingTimerDefault() reads the account-level default
  // through the usync-backed getter in the generated bindings (unlike
  // GetDisappearingTimer, which only reads per-chat group metadata). Every value
  // shown below comes from that getter — on mount, on Refresh/Retry, and again
  // after each SetDisappearingTimerDefault() write. The locally picked option is
  // never treated as evidence; the post-write re-read is the only thing that
  // updates the displayed value, so a failed save or a failed confirmation can
  // never leave a guessed default on screen.

  const timerSelectValue =
    timerSeconds !== null && STANDARD_TIMER_SECONDS.has(timerSeconds) ? String(timerSeconds) : ""
  const timerSelectOptions =
    timerSelectValue === "" ? [{ value: "", label: "Choose…" }, ...TIMER_OPTIONS] : TIMER_OPTIONS
  const timerHint = timerReadError
    ? timerReadError
    : timerSeconds === null
      ? "Reading the current default from your account…"
      : `Current default from your account: ${formatTimerSeconds(timerSeconds)}`

  // D-PRIVACYDEFENSE-001: both Advanced rows are views of ONE real server
  // value. Only "on_standard" means the protections are active. Any other
  // value (including "off", an empty/unset value, or something unrecognised)
  // is never displayed as active; an unrecognised value disables the switches
  // instead of being guessed.
  const defenseValue = values["defense"]
  const defenseKnown = defenseValue === "on_standard" || defenseValue === "off"
  // An unset/unrecognised value is shown as off (WhatsApp's default) but must
  // remain actionable — disabling the switches would make it impossible to
  // turn the protection on for accounts that never reported the field.
  const defenseOn = defenseValue === "on_standard"
  const defenseToggleDisabled = defenseBusy || loading
  const defenseHint = defenseKnown
    ? "These two protections share ONE WhatsApp account setting called \"Defense\". Changing either switch changes the same setting for both — they are not independent."
    : loading
      ? "Reading the current Defense setting from your account…"
      : "No explicit Defense value was reported; showing as off. Switching on writes on_standard to your account."

  // D-PRIVACYDEFENSE-001: a single handler serves both rows because both write
  // the same "defense" key. The requested state is sent with the real HyperMeow
  // values; only a fresh server read may update what either row displays, so a
  // failed save or a failed confirmation cannot leave a guessed state on screen.
  const handleDefenseToggle = async () => {
    if (defenseToggleDisabled) return
    const next = !defenseOn
    setDefenseBusy(true)
    setDefenseStatus(null)
    let saved = false
    try {
      await SetPrivacySetting("defense", next ? "on_standard" : "off")
      saved = true
      const confirmed = await GetPrivacySettings()
      setValues(prev => ({ ...prev, defense: confirmed.defense }))
      const confirmedOn = confirmed.defense === "on_standard"
      const confirmedKnown =
        confirmed.defense === "on_standard" || confirmed.defense === "off"
      setDefenseStatus(
        confirmedKnown
          ? {
              tone: "success",
              text: `Saved. WhatsApp now reports Defense ${confirmedOn ? "on" : "off"} for both protections.`,
            }
          : {
              tone: "error",
              text: "Saved, but the server value could not be confirmed. Reopen this screen to re-read it.",
            },
      )
    } catch (err) {
      console.error("Failed to update defense privacy setting:", err)
      setDefenseStatus({
        tone: "error",
        text: saved
          ? "Saved, but the new server value could not be confirmed. Reopen this screen to re-read it."
          : `Couldn't save that change. Defense is still ${defenseOn ? "on" : "off"}.`,
      })
    } finally {
      setDefenseBusy(false)
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <p className="text-[13px] text-light-muted dark:text-dark-muted">
        Control who can see your personal information.
      </p>

      {loading && (
        <div className="flex justify-center py-8">
          <div className="h-6 w-6 animate-spin rounded-full border-2 border-green border-t-transparent" />
        </div>
      )}

      {error && !loading && (
        <div className="rounded-xl bg-danger-tint px-3.5 py-2.5 text-[13px] font-medium text-danger-ink dark:text-danger-soft">
          {error}
        </div>
      )}

      {!loading && (
        <SettingsSection title="Who can see my personal info">
          <RowList>
            {SETTINGS.map(s => (
              <div key={s.key}>
                <SettingRow
                  title={s.label}
                  description={s.description}
                  control={
                    <SelectMenu
                      value={values[s.key] || ""}
                      options={s.options}
                      onChange={v => handleChange(s.key, v)}
                      disabled={busy === s.key}
                      ariaLabel={s.label}
                    />
                  }
                />
                {s.key === "status" &&
                  values[s.key] === "contact_blacklist" &&
                  statusBlacklist.length > 0 && (
                    <div className="px-4 pb-2.5 text-[12px] text-light-muted dark:text-dark-muted">
                      Excluded: {statusBlacklist.map(jidToPhone).join(", ")}
                    </div>
                  )}
              </div>
            ))}
          </RowList>
        </SettingsSection>
      )}

      <SettingsSection title="Messaging">
        <RowList>
          <SettingRow
            title="Blocked contacts"
            description="People whose messages and calls you do not receive."
            control={
              <span className="text-sm text-light-text dark:text-dark-text">{blockedCount}</span>
            }
            hint="Manage blocked contacts on your phone."
          />
          <div>
            <SettingRow
              title="Default message timer"
              description="How long new messages stay before disappearing. This is an account-level setting stored on your WhatsApp account."
              hint={timerHint}
              control={
                <div className="flex shrink-0 items-center gap-1.5">
                  <SelectMenu
                    value={timerSelectValue}
                    options={timerSelectOptions}
                    onChange={handleTimerChange}
                    disabled={timerReadLoading || timerBusy}
                    ariaLabel="Default message timer"
                  />
                  <ActionButton
                    variant="ghost"
                    onClick={handleTimerRefresh}
                    disabled={timerReadLoading || timerBusy}
                    className="min-h-8 px-2.5 text-[12px]"
                  >
                    Refresh
                  </ActionButton>
                </div>
              }
            />
            {timerReadError && !timerReadLoading && (
              <div className="px-4 pb-2.5">
                <ActionButton
                  variant="ghost"
                  onClick={handleTimerRefresh}
                  disabled={timerBusy}
                  className="min-h-8 px-2.5 text-[12px]"
                >
                  Retry
                </ActionButton>
              </div>
            )}
            {timerStatus && (
              <div
                className={`px-4 pb-2.5 text-[12px] font-medium ${
                  timerStatus.tone === "error"
                    ? "text-danger-ink dark:text-danger-soft"
                    : "text-green-deep dark:text-green-light"
                }`}
              >
                {timerStatus.text}
              </div>
            )}
          </div>
        </RowList>
      </SettingsSection>

      <SettingsSection title="App lock">
        <RowList>
          <SwitchRow
            title="App lock"
            description="Require a PIN when you return to this app."
            hint="Local device lock only: it does not encrypt your data and is not a WhatsApp account feature. Your PIN is stored as a salted hash, never as plaintext."
            enabled={appLockEnabled}
            onToggle={() => void handleAppLockToggle()}
            disabled={pinBusy}
          />
          <SettingRow
            title={appLockHash ? "Change PIN" : "Set PIN"}
            description="A 4–8 digit PIN. Only a random salt and a salted hash are saved."
            control={
              <ActionButton
                variant="neutral"
                disabled={pinBusy}
                onClick={() => {
                  setPinStatus(null)
                  setPinFormOpen(open => !open)
                }}
              >
                {pinFormOpen ? "Cancel" : appLockHash ? "Change PIN" : "Set PIN"}
              </ActionButton>
            }
          />
          {pinFormOpen && (
            <div ref={pinFormRef} className="flex flex-col gap-3 px-4 pb-4">
              <TextField
                label="New PIN"
                type="password"
                inputMode="numeric"
                autoComplete="new-password"
                maxLength={8}
                value={pin}
                aria-label="New PIN"
                placeholder="4–8 digits"
                onChange={event => setPin(event.target.value.replace(/\D/g, ""))}
              />
              <TextField
                label="Confirm PIN"
                type="password"
                inputMode="numeric"
                autoComplete="new-password"
                maxLength={8}
                value={pinConfirm}
                aria-label="Confirm PIN"
                placeholder="Re-enter PIN"
                onChange={event => setPinConfirm(event.target.value.replace(/\D/g, ""))}
              />
              <div className="flex items-center gap-2">
                <ActionButton disabled={pinBusy} onClick={() => void handleSavePin()}>
                  {pinBusy ? "Saving…" : "Save PIN"}
                </ActionButton>
                <ActionButton
                  variant="ghost"
                  disabled={pinBusy}
                  onClick={() => {
                    setPin("")
                    setPinConfirm("")
                    setPinStatus(null)
                    setPinFormOpen(false)
                  }}
                >
                  Cancel
                </ActionButton>
              </div>
            </div>
          )}
        </RowList>
        {pinStatus && (
          <div className="mt-2">
            <StatusBanner tone={pinStatus.tone}>{pinStatus.text}</StatusBanner>
          </div>
        )}
      </SettingsSection>

      <SettingsSection title="Advanced">
        <RowList>
          <SwitchRow
            title="Block unknown account messages"
            description="Reduce messages from accounts you don't know."
            enabled={defenseOn}
            onToggle={() => void handleDefenseToggle()}
            disabled={defenseToggleDisabled}
            hint={defenseHint}
          />
          <SwitchRow
            title="Protect IP address in calls"
            description="Hide your IP address from other people in calls."
            enabled={defenseOn}
            onToggle={() => void handleDefenseToggle()}
            disabled={defenseToggleDisabled}
            hint={defenseHint}
          />
          <SwitchRow
            title="Turn off link previews"
            description="Stop generating preview cards for links you send from this client."
            hint="Controls previews generated in this client only; it may not sync to your phone."
            enabled={disableLinkPreviews}
            onToggle={() => void handleLinkPreviewToggle()}
            disabled={linkPreviewBusy}
          />
        </RowList>
        {linkPreviewStatus && (
          <div className="mt-2">
            <StatusBanner tone={linkPreviewStatus.tone}>{linkPreviewStatus.text}</StatusBanner>
          </div>
        )}
        {defenseStatus && (
          <div className="mt-2">
            <StatusBanner tone={defenseStatus.tone}>{defenseStatus.text}</StatusBanner>
          </div>
        )}
      </SettingsSection>
    </div>
  )
}

export default PrivacySettingsScreen
