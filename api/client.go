package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/polymorfa/hypermeow/types"
)

// sessionOp registers a short client operation with the current session so a
// Logout waits for it and a call started after Logout ended the session is
// refused instead of acting on the old account.
func (a *Api) sessionOp() (func(), error) {
	_, done, err := a.op(context.Background())
	return done, err
}

// IsLoggedIn returns true if the WhatsApp client is connected and authenticated.
func (a *Api) IsLoggedIn() bool {
	if a.waClient == nil {
		return false
	}
	return a.waClient.IsLoggedIn()
}

// storedSessionPresent is the pure, offline-testable core of HasStoredSession:
// stored credentials exist exactly when the device JID is non-nil. It says
// nothing about the live socket, which is what IsLoggedIn() reports.
func storedSessionPresent(id *types.JID) bool {
	return id != nil
}

// HasStoredSession reports whether locally stored WhatsApp credentials exist,
// independent of the network. Unlike IsLoggedIn() (a live socket flag, false
// while offline), this stays true when the app is opened without internet, so
// the UI can enter the cached chats screen instead of the QR pairing screen.
// It performs no I/O and never touches the network.
func (a *Api) HasStoredSession() bool {
	if a.waClient == nil || a.waClient.Store == nil {
		return false
	}
	return storedSessionPresent(a.waClient.Store.ID)
}

// ResetConnection disconnects from the WhatsApp WebSocket and forces an
// immediate reconnect. Useful when the connection is stuck or unresponsive.
func (a *Api) ResetConnection() {
	done, err := a.sessionOp()
	if err != nil {
		return
	}
	defer done()
	if a.waClient == nil {
		return
	}
	a.waClient.ResetConnection()
	slog.Info("Connection reset requested", "source", "auth")
}

// GenerateMessageID generates a random message ID suitable for use with
// SendMessage or other message-building APIs.
func (a *Api) GenerateMessageID() string {
	if a.waClient == nil {
		return ""
	}
	return string(a.waClient.GenerateMessageID())
}

// RemoveEventHandlers removes all registered event handlers. The registration
// flag must be reset with it, otherwise a later Login believes the internal
// handler is still attached and never re-registers it.
func (a *Api) RemoveEventHandlers() {
	done, err := a.sessionOp()
	if err != nil {
		return
	}
	defer done()
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.waClient == nil {
		return
	}
	a.waClient.RemoveEventHandlers()
	a.eventHandlerSet = false
	a.eventHandlerSess = nil
	slog.Info("All event handlers removed", "source", "auth")
}

// SetForceActiveDeliveryReceipts forces delivery receipts to be sent for
// all messages, even if the contact has disabled read receipts.
func (a *Api) SetForceActiveDeliveryReceipts(active bool) {
	done, err := a.sessionOp()
	if err != nil {
		return
	}
	defer done()
	if a.waClient == nil {
		return
	}
	a.waClient.SetForceActiveDeliveryReceipts(active)
	slog.Info(fmt.Sprintf("Force active delivery receipts set to %t", active), "source", "auth")
}

// WaitForConnection blocks until the client is connected or the timeout
// elapses. Returns true if the client connected successfully.
func (a *Api) WaitForConnection(timeoutSeconds int) bool {
	if a.waClient == nil {
		return false
	}
	return a.waClient.WaitForConnection(time.Duration(timeoutSeconds) * time.Second)
}

// GetBotList fetches the list of available bots from WhatsApp.
func (a *Api) GetBotList() ([]types.BotListInfo, error) {
	ctx, done, err := a.op(a.ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if a.waClient == nil {
		return nil, fmt.Errorf("WhatsApp client is not ready")
	}
	return a.waClient.GetBotListV2(ctx)
}

// GetBotProfiles fetches detailed profiles for the given bot list entries.
func (a *Api) GetBotProfiles(botList []types.BotListInfo) ([]types.BotProfileInfo, error) {
	ctx, done, err := a.op(a.ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if a.waClient == nil {
		return nil, fmt.Errorf("WhatsApp client is not ready")
	}
	return a.waClient.GetBotProfiles(ctx, botList)
}

// ConnectWithContext connects to WhatsApp using the provided context.
// This allows the caller to cancel the connection attempt.
func (a *Api) ConnectWithContext(ctx context.Context) error {
	ctx, done, err := a.op(ctx)
	if err != nil {
		return err
	}
	defer done()
	if a.waClient == nil {
		return fmt.Errorf("WhatsApp client is not ready")
	}
	return a.waClient.ConnectContext(ctx)
}

// StoreLIDPNMapping stores a mapping between a phone number (PN) and a
// Login ID (LID) on the server.
func (a *Api) StoreLIDPNMapping(firstJID, secondJID string) error {
	ctx, done, err := a.op(a.ctx)
	if err != nil {
		return err
	}
	defer done()
	if a.waClient == nil {
		return fmt.Errorf("WhatsApp client is not ready")
	}
	first, err := types.ParseJID(firstJID)
	if err != nil {
		return err
	}
	second, err := types.ParseJID(secondJID)
	if err != nil {
		return err
	}
	a.waClient.StoreLIDPNMapping(ctx, first, second)
	return nil
}
