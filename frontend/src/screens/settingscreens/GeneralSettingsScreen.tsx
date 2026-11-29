import {
  RowList,
  SwitchRow,
  SelectMenu,
  SettingRow,
  SettingsSection,
} from "../../components/settings/ui-kit"
import { useAppSettingsStore } from "../../store/useAppSettingsStore"

const LANGUAGE_OPTIONS = [
  { value: "English", label: "English" },
  { value: "Spanish", label: "Spanish" },
  { value: "French", label: "French" },
]

const FONT_OPTIONS = [
  { value: "80%", label: "80%" },
  { value: "90%", label: "90%" },
  { value: "100% (Default)", label: "100% (Default)" },
  { value: "110%", label: "110%" },
  { value: "120%", label: "120%" },
  { value: "130%", label: "130%" },
]

const GeneralSettingsScreen = () => {
  const {
    startAtLogin,
    runInBackground,
    minimizeToTray,
    autoLogging,
    language,
    fontSize,
    updateSetting,
  } = useAppSettingsStore()

  return (
    <div className="flex flex-col gap-6">
      <SettingsSection title="Startup and session">
        <RowList>
          <SwitchRow
            title="Start amazingwhats at login"
            description="Launch amazingwhats automatically when you sign in to your computer"
            enabled={startAtLogin}
            onToggle={() => updateSetting("startAtLogin", !startAtLogin)}
          />
          <SwitchRow
            title="Run in background"
            description="Start with no window and keep the app in the tray, so messages and calls still arrive"
            enabled={runInBackground}
            onToggle={() => updateSetting("runInBackground", !runInBackground)}
          />
          <SwitchRow
            title="Minimize to system tray"
            description="Keep amazingwhats running after closing the application window"
            enabled={minimizeToTray}
            onToggle={() => updateSetting("minimizeToTray", !minimizeToTray)}
          />
          <SwitchRow
            title="Enable app log file"
            description="Write a fresh real debug log each start for Health > App log"
            hint="Takes effect after restarting the app."
            enabled={autoLogging}
            onToggle={() => updateSetting("autoLogging", !autoLogging)}
          />
        </RowList>
      </SettingsSection>

      <SettingsSection title="Language and display">
        <RowList>
          <SettingRow
            title="Language"
            description="Choose the language used by the app"
            hint="Not available yet — the interface is currently English only."
            control={
              <SelectMenu
                value={language}
                options={LANGUAGE_OPTIONS}
                onChange={value => updateSetting("language", value)}
                ariaLabel="Language"
                disabled
              />
            }
          />
          <SettingRow
            title="Font size"
            description="Adjust the size of text throughout the app"
            control={
              <SelectMenu
                value={fontSize}
                options={FONT_OPTIONS}
                onChange={value => updateSetting("fontSize", value)}
                ariaLabel="Font size"
              />
            }
          />
        </RowList>
      </SettingsSection>
    </div>
  )
}

export default GeneralSettingsScreen
