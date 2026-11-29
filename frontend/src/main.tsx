import { createRoot } from "react-dom/client"
import "./style.css"
import App from "./App"
import { BackfillWindow } from "./components/BackfillWindow"
import { ErrorBoundary } from "./components/ErrorBoundary"
import { applyThemeClass, readCachedTheme } from "./lib/theme"

// Apply the last known theme before first render so a dark-mode user does not
// see a flash of the light theme while settings load from the backend.
applyThemeClass(readCachedTheme())

const container = document.getElementById("root")

const root = createRoot(container!)

// D-BACKFILLWINDOW-001: the dedicated progress window loads the same index
// bundle with ?window=backfill. Route only that query to the progress view;
// every other load keeps booting the full chat SPA unchanged.
const isBackfillWindow =
  new URLSearchParams(window.location.search).get("window") === "backfill"

root.render(
  <ErrorBoundary>
    {isBackfillWindow ? <BackfillWindow /> : <App />}
  </ErrorBoundary>,
)
