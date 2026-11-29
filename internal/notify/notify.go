// Package notify raises desktop notifications with a small, cross-platform
// surface. It deliberately lives outside api so each operating system can use
// its native notification backend without leaking platform types into the Wails
// service.
//
// The user actions exposed to notification servers are "open" (focus the
// chat), "reply" (focus the chat and pre-fill a typed reply), and the two call
// actions "call_accept" / "call_decline" (answer or reject a ringing call).
// Not all platforms support inline text entry; the handler always receives a
// text string, empty where the platform cannot supply one. For call actions
// the ringing call's ID is delivered in the messageID slot so the API layer
// can route straight back to AcceptCall / RejectCall.
//
// Callers raise toasts through NotifyIfUnfocused, the single focus-aware entry
// point: while the application window is focused it returns nil without ever
// contacting a platform backend, so an active user is never interrupted.
package notify

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	// AppName is the application identity shown by every notification backend.
	AppName = "amazingwhats"

	// ActionOpen raises wa:open_chat for the notification's chat.
	ActionOpen = "open"
	// ActionReply raises wa:notification_reply for the notification's message.
	ActionReply = "reply"
	// ActionAcceptCall answers the ringing call carried in messageID.
	ActionAcceptCall = "call_accept"
	// ActionDeclineCall rejects the ringing call carried in messageID.
	ActionDeclineCall = "call_decline"
)

// IsCallAction reports whether action is one of the two ringing-call actions.
// Platform activation callbacks use it to admit these actions alongside the
// message actions they already accept.
func IsCallAction(action string) bool {
	return action == ActionAcceptCall || action == ActionDeclineCall
}

// Options describes a single desktop notification. ChatJID and MessageID are
// carried back through activation callbacks so the API layer can emit the
// correct frontend events without keeping its own side table.
type Options struct {
	ChatJID   string
	MessageID string
	SenderJID string
	Title     string
	Body      string
	IconPath  string // optional override; defaults to the embedded app icon
	Image     []byte // optional message thumbnail (JPEG/PNG/...)
	Avatar    []byte // optional chat avatar; preferred over Image when present
	// FallbackAvatar is a person/group silhouette used only when neither a real
	// avatar nor a message thumbnail exists. It keeps notifications identifiable
	// without ever replacing the app icon.
	FallbackAvatar []byte
	Actions        bool // whether to expose Open/Reply actions

	// CallID marks an incoming-call notification. When set, the backend renders
	// Answer/Decline actions instead of the message Open/Reply pair and carries
	// this ID back in the ActionHandler's messageID argument.
	CallID string
	// Silent suppresses the notification sound. Call notifications ring by
	// default (a looping call tone on Windows) unless this is set.
	Silent bool

	// IgnoreFocus opts this one notification out of the focused-window guard.
	// Leave false for ordinary alerts: NotifyIfUnfocused suppresses them while
	// the app window is focused. It exists only for alerts the user explicitly
	// requests from inside the focused UI (e.g. the Settings test toast), where
	// suppression would make the requested action look broken.
	IgnoreFocus bool
}

// ActionHandler is invoked when the user activates a notification action.
// text is the inline reply where supported, otherwise empty. For call actions
// messageID is the ringing call's ID and text is always empty.
type ActionHandler func(action, chatJID, messageID, text string)

var (
	handlerMu     sync.RWMutex
	actionHandler ActionHandler
)

// SetActionHandler installs the single process-wide notification callback.
// It is safe to call more than once; the latest handler wins. The API service
// registers exactly once via api.New.
func SetActionHandler(h ActionHandler) {
	handlerMu.Lock()
	actionHandler = h
	handlerMu.Unlock()
}

// dispatch is the single entry point from every platform callback.
func dispatch(action, chatJID, messageID, text string) {
	handlerMu.RLock()
	h := actionHandler
	handlerMu.RUnlock()
	if h != nil {
		h(action, chatJID, messageID, text)
	}
}

// ---- Focus-aware delivery -------------------------------------------------
//
// The API service mirrors its window focus state here on every focus/blur
// event, so one switch suppresses all notification kinds (messages, calls,
// downloads, status reactions) instead of each call site guarding itself.

var (
	focusMu    sync.RWMutex
	appFocused bool

	// notifyBackend is the platform primitive. It is a variable only so offline
	// unit tests can stub it; production always dispatches to the platform
	// Notify implementation selected at build time.
	backendMu     sync.RWMutex
	notifyBackend = Notify
)

// SetAppFocused records whether the application window is currently focused.
// While focused, NotifyIfUnfocused returns nil without raising any OS toast.
// The zero value (false) is deliberate: a tray-only/hidden startup must keep
// notifications enabled until the window actually receives focus.
func SetAppFocused(focused bool) {
	focusMu.Lock()
	appFocused = focused
	focusMu.Unlock()
}

// IsAppFocused reports the last value passed to SetAppFocused.
func IsAppFocused() bool {
	focusMu.RLock()
	defer focusMu.RUnlock()
	return appFocused
}

// shouldDeliver reports whether opts may raise a toast in the current focus
// state. Suppression is the default; only an explicit IgnoreFocus opt-out
// keeps a notification visible while the app is focused.
func shouldDeliver(opts Options) bool {
	return opts.IgnoreFocus || !IsAppFocused()
}

// NotifyIfUnfocused is the single entry point for desktop notifications. It
// raises exactly one OS toast via the platform backend unless the app window
// is focused, in which case it returns nil without contacting that backend.
// Suppressed delivery is not an error: the user is already looking at the app
// and will see the same information in-app. Backend errors still propagate
// unchanged so callers can log a genuine delivery failure.
func NotifyIfUnfocused(opts Options) error {
	if !shouldDeliver(opts) {
		return nil
	}
	backendMu.RLock()
	fn := notifyBackend
	backendMu.RUnlock()
	return fn(opts)
}

// appIconPNG is the real 512x512 application icon. go:embed cannot reference a
// parent directory, so build/appicon.png is copied here and kept in sync.
//
//go:embed appicon.png
var appIconPNG []byte

var (
	iconMu      sync.Mutex
	iconPath    string
	iconPathErr error
)

// writeAppIcon extracts the embedded icon to a stable, private path once. Each
// backend needs a real file (freedesktop app_icon and Windows toast.Icon both
// take paths), and keeping a single path avoids leaving temp files behind for
// every notification.
func writeAppIcon() (string, error) {
	iconMu.Lock()
	defer iconMu.Unlock()
	if iconPath != "" {
		return iconPath, nil
	}
	if iconPathErr != nil {
		return "", iconPathErr
	}

	// A fresh private directory avoids writable-path/symlink races in the
	// shared temp folder; it lives for the process lifetime (a few KB).
	dir, err := os.MkdirTemp("", "amazingwhats-notify-")
	if err != nil {
		iconPathErr = fmt.Errorf("create notification icon dir: %w", err)
		return "", iconPathErr
	}
	path := filepath.Join(dir, "appicon.png")
	if err := os.WriteFile(path, appIconPNG, 0o600); err != nil {
		iconPathErr = fmt.Errorf("write notification icon: %w", err)
		return "", iconPathErr
	}
	iconPath = path
	return iconPath, nil
}

// resolveIconPath prefers an explicit caller override, then the embedded icon.
func resolveIconPath(opts Options) (string, error) {
	if opts.IconPath != "" {
		return opts.IconPath, nil
	}
	return writeAppIcon()
}
