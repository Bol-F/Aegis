package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/Bol-F/Aegis/internal/notify/telegram"
)

// NotificationsConfig names the channel that tells people about new reviews.
type NotificationsConfig struct {
	// ConsoleURL is the origin of the console in the links. It must be one of the
	// accepted origins of management_listener.
	ConsoleURL string          `json:"console_url"`
	Telegram   *TelegramConfig `json:"telegram"`
}

// TelegramConfig is one bot and the one chat that it writes to. Everybody in the
// chat sees the agent, the tool and the resource of each review.
type TelegramConfig struct {
	ChatID string `json:"chat_id"`
	// TokenFile is a file in secrets_dir with the token of the bot.
	TokenFile string `json:"token_file"`
	// Origin is another server of the Bot API. Then root_ca, networks and public
	// have the meaning that they have for a target.
	Origin   string   `json:"origin"`
	RootCA   string   `json:"root_ca"`
	Networks []string `json:"networks"`
	Public   bool     `json:"public"`
}

func (c *Config) validateNotifications() error {
	n := c.Notifications
	switch {
	case n == nil:
		return nil
	case !slices.Contains(c.Management.Origins, n.ConsoleURL):
		return errors.New("notifications need a console_url that is an accepted origin of management_listener")
	case n.Telegram == nil:
		return errors.New("notifications need telegram")
	case !plainName(n.Telegram.TokenFile):
		return errors.New("telegram token_file must be a name in secrets_dir")
	case n.Telegram.Origin == "" && (n.Telegram.RootCA != "" || len(n.Telegram.Networks) > 0 || n.Telegram.Public):
		return errors.New("telegram takes root_ca, networks and public only together with an origin")
	}
	_, err := c.networks("telegram", n.Telegram.target())
	return err
}

// target gives the service of the channel the same rules as a target.
func (t *TelegramConfig) target() TargetConfig {
	if t.Origin == "" {
		return TargetConfig{Origin: telegram.Origin, Public: true}
	}
	return TargetConfig{Origin: t.Origin, RootCA: t.RootCA, Networks: t.Networks, Public: t.Public}
}

// bot returns the configured bot, or nil without notifications.
func (c *Config) bot() (*telegram.Bot, error) {
	if c.Notifications == nil {
		return nil, nil
	}
	n := c.Notifications.Telegram
	at := n.target()
	networks, err := c.networks("telegram", at)
	if err != nil {
		return nil, err
	}
	roots, err := issuers(at)
	if err != nil {
		return nil, err
	}
	token, err := c.secret(n.TokenFile)
	if err != nil {
		return nil, err
	}
	bot, err := telegram.New(telegram.Config{Token: token, Chat: n.ChatID, Origin: at.Origin, RootCAs: roots, Networks: networks, Public: at.Public})
	if err != nil {
		return nil, fmt.Errorf("notifications: %w", err)
	}
	return bot, nil
}

// runNotify lets an operator see that a message arrives before a review does.
func runNotify(ctx context.Context, args []string) error {
	c, err := configFlag("notify", args)
	if err != nil {
		return err
	}
	bot, err := c.bot()
	if err != nil {
		return err
	}
	if bot == nil {
		return errors.New("the configuration has no notifications")
	}
	if err := bot.Test(ctx); err != nil {
		return fmt.Errorf("the test message did not arrive: %w", err)
	}
	_, err = fmt.Fprintln(os.Stdout, "The test message arrived.")
	return err
}
