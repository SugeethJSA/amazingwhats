package wa

import (
	"context"
	"fmt"
	"strings"

	"github.com/lugvitc/amazingwhats/internal/settings"
	_ "github.com/mattn/go-sqlite3"
	"github.com/polymorfa/hypermeow"
	"github.com/polymorfa/hypermeow/proto/waCompanionReg"
	"github.com/polymorfa/hypermeow/socket"
	waStore "github.com/polymorfa/hypermeow/store"
	"github.com/polymorfa/hypermeow/store/sqlstore"
	waLog "github.com/polymorfa/hypermeow/util/log"
	"google.golang.org/protobuf/proto"
)

// configureHistorySync advertises on-demand history sync in DeviceProps,
// which is serialized into the companion registration payload at pairing
// time. It must run before a new device is paired; an already-paired session
// keeps the props it registered with, so this never mutates an existing
// session.
//
// RequireFullSync is deliberately left untouched: api/auth.go
// applyFullHistoryRelink owns it for the user's "Request full history on next
// link" opt-in and restores the previous value after pairing.
func configureHistorySync() {
	if waStore.DeviceProps == nil {
		return
	}
	if waStore.DeviceProps.HistorySyncConfig == nil {
		waStore.DeviceProps.HistorySyncConfig = &waCompanionReg.DeviceProps_HistorySyncConfig{}
	}
	config := waStore.DeviceProps.HistorySyncConfig
	config.FullSyncDaysLimit = proto.Uint32(365)
	config.FullSyncSizeMbLimit = proto.Uint32(1024)
	config.StorageQuotaMb = proto.Uint32(10240)
	config.RecentSyncDaysLimit = proto.Uint32(30)
	config.InitialSyncMaxMessagesPerChat = proto.Uint32(100)
	config.OnDemandReady = proto.Bool(true)
	config.CompleteOnDemandReady = proto.Bool(true)
}

func NewClient(ctx context.Context, container *sqlstore.Container) (*whatsmeow.Client, error) {
	configureHistorySync()
	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("get device store: %w", err)
	}
	clientLog := waLog.Stdout("Client", settings.GetLogLevel(), true)
	cli := whatsmeow.NewClient(deviceStore, clientLog)
	// HyperMeow: race both WhatsApp Web websocket endpoints (443 and 5222),
	// matching the official web client. Some networks throttle one of them for
	// long-lived upgrades; the first successful connection wins and the loser
	// is closed with code 1000. Must be set before Connect.
	cli.SocketConfig = &whatsmeow.SocketConfig{
		RaceURLs: append([]string(nil), socket.RaceURLs...),
	}
	cli.EmitAppStateEventsOnFullSync = true
	// Reconnect automatically on transient failures (network blips, server
	// restarts). This is the primary recovery path. The app-level reconnectLoop
	// in the API layer is only a fallback for when whatsmeow gives up: it
	// yields immediately whenever IsConnected() is already true and is
	// cancelled by a Connected event, so the two layers never fight over the
	// same websocket.
	cli.EnableAutoReconnect = true
	// Trust identity changes without user confirmation, like WhatsApp Web
	// does for paired devices. Avoids a hard failure when a contact changes
	// their security code.
	cli.AutoTrustIdentity = true
	// Send privacy tokens alongside media and message requests so contacts
	// with privacy settings enabled can still interact normally.
	cli.SendReportingTokens = true
	// Tune the built-in auto-reconnect: keep retrying on network errors, but
	// give up on auth/version failures that a reconnect can never fix.
	cli.AutoReconnectHook = func(err error) bool {
		if err == nil {
			return true
		}
		msg := err.Error()
		for _, fatal := range []string{"401", "403", "conflict", "old version", "version", "logout"} {
			if strings.Contains(strings.ToLower(msg), fatal) {
				return false
			}
		}
		return true
	}
	return cli, nil
}
