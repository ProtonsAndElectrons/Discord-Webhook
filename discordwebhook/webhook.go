package discordwebhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Message is the JSON payload accepted by Discord incoming webhooks.
type Message struct {
	Content   string  `json:"content,omitempty"`
	Username  string  `json:"username,omitempty"`
	AvatarURL string  `json:"avatar_url,omitempty"`
	Embeds    []Embed `json:"embeds,omitempty"`
}

// Embed is a Discord rich embed.
type Embed struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Color       int          `json:"color,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
	Footer      *EmbedFooter `json:"footer,omitempty"`
}

// EmbedField is a named field in a Discord embed.
type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// EmbedFooter is optional footer text for an embed.
type EmbedFooter struct {
	Text string `json:"text,omitempty"`
}

// SendMessage posts a message to a Discord webhook URL.
func SendMessage(webhookURL string, message Message) error {
	return SendMessageContext(context.Background(), http.DefaultClient, webhookURL, message)
}

// SendMessageContext posts a message to a Discord webhook URL using the given
// context and HTTP client.
func SendMessageContext(ctx context.Context, client *http.Client, webhookURL string, message Message) error {
	if strings.TrimSpace(webhookURL) == "" {
		return fmt.Errorf("discord webhook URL is required")
	}
	if client == nil {
		client = http.DefaultClient
	}

	payload, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("marshal discord webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create discord webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send discord webhook request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("discord webhook returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	return nil
}
