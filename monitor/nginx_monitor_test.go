package monitor

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dashchunggk/Discord-Webhook/discordwebhook"
)

func TestParseNginxLogLine(t *testing.T) {
	line := `127.0.0.1 - - [10/Oct/2023:13:55:36 +0000] "GET /api/v1/checkout HTTP/1.1" 502 150 "-" "Mozilla/5.0"`

	details, err := ParseNginxLogLine(line)
	if err != nil {
		t.Fatalf("ParseNginxLogLine returned error: %v", err)
	}

	if details.ClientIP != "127.0.0.1" {
		t.Fatalf("ClientIP = %q, want 127.0.0.1", details.ClientIP)
	}
	if details.Method != "GET" || details.Path != "/api/v1/checkout" || details.Protocol != "HTTP/1.1" {
		t.Fatalf("request parsed as %q %q %q", details.Method, details.Path, details.Protocol)
	}
	if details.StatusCode != http.StatusBadGateway {
		t.Fatalf("StatusCode = %d, want 502", details.StatusCode)
	}
	if !details.IsServerError() {
		t.Fatal("expected 502 to be treated as a server error")
	}
}

func TestParseNginxLogLineRejectsMalformedLine(t *testing.T) {
	if _, err := ParseNginxLogLine("not an nginx access log"); err == nil {
		t.Fatal("expected malformed line to return an error")
	}
}

func TestProcessLineIgnoresNon5xxAndSends5xx(t *testing.T) {
	var sent []discordwebhook.Message
	monitor := NewNginxMonitor(Config{
		WebhookURL:          "https://discord.example/webhook",
		DeduplicationWindow: time.Hour,
		Clock:               fixedClock(time.Date(2026, 6, 2, 7, 0, 0, 0, time.UTC)),
	})
	monitor.Send = func(_ context.Context, webhookURL string, message discordwebhook.Message) error {
		if webhookURL != "https://discord.example/webhook" {
			t.Fatalf("webhookURL = %q", webhookURL)
		}
		sent = append(sent, message)
		return nil
	}

	okLine := `127.0.0.1 - - [10/Oct/2023:13:55:36 +0000] "GET /health HTTP/1.1" 200 2 "-" "curl/8.0"`
	errorLine := `203.0.113.20 - - [10/Oct/2023:13:56:36 +0000] "POST /checkout HTTP/1.1" 500 42 "-" "Mozilla/5.0"`

	if err := monitor.ProcessLine(context.Background(), okLine); err != nil {
		t.Fatalf("ProcessLine 200 returned error: %v", err)
	}
	if err := monitor.ProcessLine(context.Background(), errorLine); err != nil {
		t.Fatalf("ProcessLine 500 returned error: %v", err)
	}

	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(sent))
	}
	if got := sent[0].Embeds[0].Fields[0].Value; got != "500 Internal Server Error" {
		t.Fatalf("status field = %q", got)
	}
	if got := sent[0].Embeds[0].Fields[2].Value; got != "POST /checkout HTTP/1.1" {
		t.Fatalf("request field = %q", got)
	}
}

func TestProcessLineDeduplicatesAndRateLimits(t *testing.T) {
	now := time.Date(2026, 6, 2, 7, 0, 0, 0, time.UTC)
	sendCount := 0
	monitor := NewNginxMonitor(Config{
		WebhookURL:          "https://discord.example/webhook",
		MaxAlertsPerWindow:  2,
		RateLimitWindow:     time.Minute,
		DeduplicationWindow: 30 * time.Second,
		Clock:               func() time.Time { return now },
	})
	monitor.Send = func(context.Context, string, discordwebhook.Message) error {
		sendCount++
		return nil
	}

	first := `203.0.113.20 - - [10/Oct/2023:13:56:36 +0000] "POST /checkout HTTP/1.1" 500 42 "-" "Mozilla/5.0"`
	duplicate := `203.0.113.20 - - [10/Oct/2023:13:56:37 +0000] "POST /checkout HTTP/1.1" 500 42 "-" "Mozilla/5.0"`
	second := `203.0.113.21 - - [10/Oct/2023:13:56:38 +0000] "POST /cart HTTP/1.1" 502 42 "-" "Mozilla/5.0"`
	third := `203.0.113.22 - - [10/Oct/2023:13:56:39 +0000] "GET /admin HTTP/1.1" 503 42 "-" "Mozilla/5.0"`

	for _, line := range []string{first, duplicate, second, third} {
		if err := monitor.ProcessLine(context.Background(), line); err != nil {
			t.Fatalf("ProcessLine returned error: %v", err)
		}
	}

	if sendCount != 2 {
		t.Fatalf("sendCount = %d, want 2", sendCount)
	}

	now = now.Add(time.Minute)
	if err := monitor.ProcessLine(context.Background(), third); err != nil {
		t.Fatalf("ProcessLine after next window returned error: %v", err)
	}
	if sendCount != 3 {
		t.Fatalf("sendCount after next window = %d, want 3", sendCount)
	}
}

func TestBuildAlertMessageTruncatesLongUserAgent(t *testing.T) {
	details := &ErrorLogDetails{
		ClientIP:   "203.0.113.20",
		Method:     "GET",
		Path:       "/problem",
		Protocol:   "HTTP/1.1",
		StatusCode: http.StatusGatewayTimeout,
		Timestamp:  time.Date(2026, 6, 2, 7, 0, 0, 0, time.UTC),
		UserAgent:  strings.Repeat("a", MaxUserAgentLength+20),
	}

	message := BuildAlertMessage(details)
	if len(message.Embeds) != 1 {
		t.Fatalf("embeds = %d, want 1", len(message.Embeds))
	}
	userAgent := message.Embeds[0].Fields[3].Value
	if len(userAgent) != MaxUserAgentLength {
		t.Fatalf("user-agent length = %d, want %d", len(userAgent), MaxUserAgentLength)
	}
}

func fixedClock(value time.Time) func() time.Time {
	return func() time.Time { return value }
}
