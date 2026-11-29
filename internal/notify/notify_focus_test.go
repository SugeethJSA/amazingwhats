package notify

import (
	"errors"
	"testing"
)

// stubBackend replaces the platform notification primitive for the duration of
// a test so no real Windows/Linux toast is ever raised. The mutex mirrors the
// one NotifyIfUnfocused uses to read the backend.
func stubBackend(t *testing.T, fn func(Options) error) {
	t.Helper()
	backendMu.Lock()
	previous := notifyBackend
	notifyBackend = fn
	backendMu.Unlock()
	t.Cleanup(func() {
		backendMu.Lock()
		notifyBackend = previous
		backendMu.Unlock()
	})
}

// setFocus installs a focus state for a test and restores it afterwards so
// tests never leak focus into one another.
func setFocus(t *testing.T, focused bool) {
	t.Helper()
	previous := IsAppFocused()
	SetAppFocused(focused)
	t.Cleanup(func() { SetAppFocused(previous) })
}

func TestNotifyIfUnfocusedSuppressesWhileFocused(t *testing.T) {
	setFocus(t, true)
	calls := 0
	stubBackend(t, func(Options) error {
		calls++
		return errors.New("platform backend must not run while focused")
	})

	// A suppressed notification is intentional, not a failure: callers get nil
	// and must not report a false "notification sent" success to the user.
	if err := NotifyIfUnfocused(Options{Title: "title", Body: "body"}); err != nil {
		t.Fatalf("suppressed notification returned %v, want nil", err)
	}
	if calls != 0 {
		t.Fatalf("platform backend called %d times while focused, want 0", calls)
	}
}

func TestNotifyIfUnfocusedDeliversWhileUnfocused(t *testing.T) {
	setFocus(t, false)
	wantErr := errors.New("backend failure")
	calls := 0
	var got Options
	stubBackend(t, func(opts Options) error {
		calls++
		got = opts
		return wantErr
	})

	opts := Options{Title: "title", Body: "body", Actions: true, CallID: "call-1"}
	if err := NotifyIfUnfocused(opts); !errors.Is(err, wantErr) {
		t.Fatalf("backend error = %v, want it to propagate unchanged", err)
	}
	if calls != 1 {
		t.Fatalf("platform backend called %d times, want 1", calls)
	}
	if got.Title != opts.Title || got.Body != opts.Body || !got.Actions || got.CallID != opts.CallID {
		t.Fatalf("platform backend received %+v, want %+v", got, opts)
	}
}

func TestNotifyIfUnfocusedHonoursIgnoreFocus(t *testing.T) {
	setFocus(t, true)
	calls := 0
	stubBackend(t, func(Options) error {
		calls++
		return nil
	})

	if err := NotifyIfUnfocused(Options{IgnoreFocus: true}); err != nil {
		t.Fatalf("explicit opt-out returned %v, want nil", err)
	}
	if calls != 1 {
		t.Fatalf("IgnoreFocus backend calls = %d, want 1", calls)
	}
}

func TestShouldDeliverFocusTruthTable(t *testing.T) {
	for _, tc := range []struct {
		name        string
		focused     bool
		ignoreFocus bool
		want        bool
	}{
		{"unfocused normal alert", false, false, true},
		{"focused normal alert", true, false, false},
		{"unfocused opt-out", false, true, true},
		{"focused opt-out", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFocus(t, tc.focused)
			if got := shouldDeliver(Options{IgnoreFocus: tc.ignoreFocus}); got != tc.want {
				t.Fatalf("shouldDeliver(focused=%v, ignoreFocus=%v) = %v, want %v",
					tc.focused, tc.ignoreFocus, got, tc.want)
			}
		})
	}
}
