package api

import (
	"context"
	"fmt"
	"goprint/config"
	"log"
	"strings"
	"sync"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

var (
	botDispatcher   *dispatcher.EventDispatcher
	botClient       *larkws.Client
	botDispatcherMu sync.Mutex
)

func newBotEventDispatcher(cfg *config.Config) *dispatcher.EventDispatcher {
	return configureBotEventHandlers(dispatcher.NewEventDispatcher(cfg.Bot.VerificationToken, cfg.Bot.EncryptKey))
}

func newLongConnectionBotEventDispatcher() *dispatcher.EventDispatcher {
	// Long connections authenticate at the WebSocket layer with app_id and
	// app_secret, so Webhook verification/encryption settings do not apply.
	return configureBotEventHandlers(dispatcher.NewEventDispatcher("", ""))
}

func configureBotEventHandlers(eventDispatcher *dispatcher.EventDispatcher) *dispatcher.EventDispatcher {
	return eventDispatcher.
		OnP2MessageReceiveV1(func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
			go processMessageEvent(getConfig(), event)
			return nil
		}).
		OnP2CardActionTrigger(func(ctx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			return processCardAction(ctx, getConfig(), event), nil
		})
}

// StartBot starts Feishu's persistent WebSocket connection for bot events and
// card callbacks. The SDK owns reconnecting and pinging the connection, so the
// caller only needs to keep ctx alive for the lifetime of the process.
func StartBot(ctx context.Context) error {
	cfg := getConfig()
	if cfg == nil || !cfg.Bot.Enabled {
		return nil
	}

	appID := strings.TrimSpace(cfg.Auth.Feishu.AppID)
	appSecret := strings.TrimSpace(cfg.Auth.Feishu.AppSecret)
	if appID == "" || appSecret == "" {
		return fmt.Errorf("auth.feishu.app_id and auth.feishu.app_secret are required when bot.enabled=true")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	botDispatcherMu.Lock()
	if botClient != nil {
		botDispatcherMu.Unlock()
		return nil
	}
	if botDispatcher == nil {
		botDispatcher = newLongConnectionBotEventDispatcher()
	}
	eventDispatcher := botDispatcher
	client := larkws.NewClient(
		appID,
		appSecret,
		larkws.WithEventHandler(eventDispatcher),
		larkws.WithLogLevel(larkcore.LogLevelInfo),
	)
	botClient = client
	botDispatcherMu.Unlock()

	startBotSessionCleaner()
	log.Printf("[bot] starting Feishu long connection")
	go func() {
		if err := client.Start(ctx); err != nil {
			log.Printf("[bot] Feishu long connection stopped: %v", err)
		}
	}()
	return nil
}
