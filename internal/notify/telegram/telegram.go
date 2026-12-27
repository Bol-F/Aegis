// Package telegram sends messages of a bot to one chat over the Bot API.
package telegram

import (
	"context"
	"crypto/x509"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Bol-F/Aegis/internal/connectors/outbound"
	"github.com/Bol-F/Aegis/internal/notify"
)

// Origin is the public Bot API.
const Origin = "https://api.telegram.org"

var (
	tokenFormat = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{20,100}$`)
	chatFormat  = regexp.MustCompile(`^-?[1-9][0-9]{0,18}$`)
)

// Config names the bot, its chat and the service that carries the messages.
type Config struct {
	Token, Chat string
	// Origin is another server of the Bot API. Then RootCAs and either Networks or
	// Public have the meaning that they have for a target.
	Origin   string
	RootCAs  *x509.CertPool
	Networks []netip.Prefix
	Public   bool
}

// Bot is one bot and the chat that it writes to.
type Bot struct {
	client *outbound.Client
	path   string // It holds the token.
	chat   int64
}

var _ notify.Channel = (*Bot)(nil)

// New checks the settings. A chat has a number, so a bot never writes to a
// public channel, which has a name.
func New(c Config) (*Bot, error) {
	client, err := outbound.New(outbound.Address{Origin: c.Origin, RootCAs: c.RootCAs, Networks: c.Networks, Public: c.Public})
	if err != nil {
		return nil, err
	}
	if !tokenFormat.MatchString(c.Token) {
		return nil, errors.New("the file does not hold the token of a Telegram bot")
	}
	id, err := strconv.ParseInt(c.Chat, 10, 64)
	if err != nil || !chatFormat.MatchString(c.Chat) {
		return nil, errors.New("chat_id must be the number of a Telegram chat")
	}
	return &Bot{client: client, path: "/bot" + c.Token + "/sendMessage", chat: id}, nil
}

type entity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

// text collects plain ASCII, so an offset in bytes is one in UTF-16 units.
type text struct {
	strings.Builder
	entities []entity
}

// line adds a label and a value. As code the value is neither a link nor a
// mention nor a command, whatever it says.
func (t *text) line(label, value string) {
	t.WriteString(label + ": ")
	value = plain(value)
	t.entities = append(t.entities, entity{"code", t.Len(), len(value)})
	t.WriteString(value + "\n")
}

// longest bounds each value. A message may have 4096 characters.
const longest = 300

// plain keeps one line of visible ASCII and writes everything else as an escape.
func plain(s string) string {
	quoted := strconv.QuoteToASCII(s)
	if out := quoted[1 : len(quoted)-1]; out != "" {
		if len(out) > longest {
			return out[:longest] + "..."
		}
		return out
	}
	return "-"
}

func compose(m notify.Message) *text {
	t := &text{}
	t.WriteString("Aegis: a review is waiting\n")
	t.line("Agent", m.Agent)
	t.line("Tool", m.Tool)
	t.line("Integration", m.Integration)
	t.line("Resource", m.Resource)
	left := "less than a minute"
	if n := int(m.Left / time.Minute); n > 0 {
		left = fmt.Sprintf("%d min", n)
	}
	fmt.Fprintf(t, "Decide before %s (%s left)\n%s", m.Deadline.UTC().Format("2006-01-02 15:04:05 UTC"), left, m.Link)
	return t
}

// Send implements notify.Channel.
func (b *Bot) Send(ctx context.Context, m notify.Message) error {
	t := compose(m)
	return b.post(ctx, t.String(), t.entities)
}

// Test sends one message that names no agent.
func (b *Bot) Test(ctx context.Context) error {
	return b.post(ctx, "Aegis can write to this chat. New reviews will be announced here.", nil)
}

func (b *Bot) post(ctx context.Context, text string, entities []entity) error {
	body, err := json.Marshal(struct {
		Chat     int64           `json:"chat_id"`
		Text     string          `json:"text"`
		Entities []entity        `json:"entities,omitempty"`
		Preview  map[string]bool `json:"link_preview_options"`
	}{b.chat, text, entities, map[string]bool{"is_disabled": true}})
	if err != nil {
		return &notify.Failure{Why: "the message could not be written"}
	}
	status, data, err := b.client.Post(ctx, b.path, body)
	if err != nil {
		return &notify.Failure{Why: err.Error()} // Post has fixed words without the path.
	}
	var answer struct {
		OK         bool `json:"ok"`
		Code       int  `json:"error_code"`
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
			NewChat    int64 `json:"migrate_to_chat_id"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		answer.OK, answer.Code = false, 0
	}
	if status == http.StatusOK && answer.OK {
		return nil
	}
	if answer.Code == 0 {
		answer.Code = status
	}
	f := &notify.Failure{Why: "Telegram answered with an error", After: time.Duration(min(max(answer.Parameters.RetryAfter, 0), 86400)) * time.Second}
	switch {
	case answer.Parameters.NewChat != 0:
		f.Why = "the Telegram group became a supergroup and has a new chat_id"
	case answer.Code == http.StatusUnauthorized || answer.Code == http.StatusNotFound:
		f.Why = "Telegram does not know the token of the bot"
	case answer.Code == http.StatusForbidden:
		f.Why = "the Telegram bot may not write to this chat"
	case answer.Code == http.StatusBadRequest:
		f.Why = "Telegram refused the chat or the message"
	case answer.Code == http.StatusTooManyRequests:
		f.Why = "Telegram accepts no more messages for now"
	}
	return f
}
