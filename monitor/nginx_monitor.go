package monitor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dashchunggk/Discord-Webhook/discordwebhook"
)

const (
	EnvWebhookURL              = "DISCORD_WEBHOOK_URL"
	EnvLogFilePath             = "NGINX_LOG_FILE"
	EnvPollInterval            = "NGINX_MONITOR_POLL_INTERVAL"
	EnvRateLimitWindow         = "NGINX_MONITOR_RATE_LIMIT_WINDOW"
	EnvMaxAlertsPerWindow      = "NGINX_MONITOR_MAX_ALERTS"
	EnvDeduplicationWindow     = "NGINX_MONITOR_DEDUP_WINDOW"
	DefaultPollInterval        = time.Second
	DefaultRateLimitWindow     = time.Minute
	DefaultDeduplicationWindow = time.Minute
	DefaultMaxAlertsPerWindow  = 10
	MaxUserAgentLength         = 160
)

// Config controls the nginx access-log monitor.
type Config struct {
	LogFilePath         string
	WebhookURL          string
	PollInterval        time.Duration
	RateLimitWindow     time.Duration
	MaxAlertsPerWindow  int
	DeduplicationWindow time.Duration
	TailFromStart       bool
	HTTPClient          *http.Client
	LineParser          func(string) (*ErrorLogDetails, error)
	Clock               func() time.Time
}

// ErrorLogDetails is the parsed subset of an nginx access-log entry needed for
// a 5xx Discord alert.
type ErrorLogDetails struct {
	ClientIP     string
	RawTimestamp string
	Timestamp    time.Time
	Method       string
	Path         string
	Protocol     string
	StatusCode   int
	Bytes        string
	Referer      string
	UserAgent    string
	RawLine      string
}

// NginxMonitor tails an nginx access log and dispatches Discord alerts for 5xx
// responses.
type NginxMonitor struct {
	config Config

	mu               sync.Mutex
	alertWindowStart time.Time
	alertCount       int
	lastSent         map[string]time.Time

	Send func(context.Context, string, discordwebhook.Message) error
}

// ConfigFromEnv builds a monitor config from environment variables.
func ConfigFromEnv() Config {
	config := Config{
		LogFilePath:         os.Getenv(EnvLogFilePath),
		WebhookURL:          os.Getenv(EnvWebhookURL),
		PollInterval:        durationFromEnv(EnvPollInterval, DefaultPollInterval),
		RateLimitWindow:     durationFromEnv(EnvRateLimitWindow, DefaultRateLimitWindow),
		MaxAlertsPerWindow:  intFromEnv(EnvMaxAlertsPerWindow, DefaultMaxAlertsPerWindow),
		DeduplicationWindow: durationFromEnv(EnvDeduplicationWindow, DefaultDeduplicationWindow),
	}
	return config
}

// NewFromEnv creates an nginx monitor using environment-driven configuration.
func NewFromEnv() *NginxMonitor {
	return NewNginxMonitor(ConfigFromEnv())
}

// NewNginxMonitor creates an nginx monitor.
func NewNginxMonitor(config Config) *NginxMonitor {
	config = normalizeConfig(config)
	monitor := &NginxMonitor{
		config:   config,
		lastSent: make(map[string]time.Time),
	}
	monitor.Send = func(ctx context.Context, webhookURL string, message discordwebhook.Message) error {
		return discordwebhook.SendMessageContext(ctx, config.HTTPClient, webhookURL, message)
	}
	return monitor
}

// StartTailing monitors the configured log file until the context is canceled.
func (m *NginxMonitor) StartTailing(ctx context.Context) error {
	if strings.TrimSpace(m.config.LogFilePath) == "" {
		return fmt.Errorf("nginx log file path is required")
	}
	if strings.TrimSpace(m.config.WebhookURL) == "" {
		return fmt.Errorf("discord webhook URL is required")
	}

	var file *os.File
	var reader *bufio.Reader
	var offset int64
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if file == nil {
			opened, startOffset, err := openLogForTail(m.config.LogFilePath, !m.config.TailFromStart)
			if err != nil {
				if wait(ctx, m.config.PollInterval) {
					return ctx.Err()
				}
				continue
			}
			file = opened
			offset = startOffset
			reader = bufio.NewReader(file)
		}

		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			offset += int64(len(line))
			if processErr := m.ProcessLine(ctx, strings.TrimRight(line, "\r\n")); processErr != nil {
				return processErr
			}
		}

		if err == nil {
			continue
		}
		if err != io.EOF {
			_ = file.Close()
			file = nil
			reader = nil
			if wait(ctx, m.config.PollInterval) {
				return ctx.Err()
			}
			continue
		}

		rotated, statErr := logWasRotated(file, m.config.LogFilePath, offset)
		if statErr == nil && rotated {
			_ = file.Close()
			file = nil
			reader = nil
			continue
		}
		if wait(ctx, m.config.PollInterval) {
			return ctx.Err()
		}
	}
}

// ProcessLine parses one access-log line and sends an alert when it is a 5xx
// response. Malformed and non-5xx lines are ignored.
func (m *NginxMonitor) ProcessLine(ctx context.Context, line string) error {
	details, err := m.config.LineParser(line)
	if err != nil || !details.IsServerError() {
		return nil
	}
	if !m.shouldSend(details) {
		return nil
	}
	return m.Send(ctx, m.config.WebhookURL, BuildAlertMessage(details))
}

// IsServerError reports whether the parsed status code is in the 5xx range.
func (d *ErrorLogDetails) IsServerError() bool {
	return d != nil && d.StatusCode >= 500 && d.StatusCode <= 599
}

// ParseNginxLogLine parses the common nginx combined access-log format.
func ParseNginxLogLine(line string) (*ErrorLogDetails, error) {
	scanner := newLogScanner(line)
	clientIP, ok := scanner.nextToken()
	if !ok {
		return nil, fmt.Errorf("missing client IP")
	}
	if _, ok = scanner.nextToken(); !ok {
		return nil, fmt.Errorf("missing ident field")
	}
	if _, ok = scanner.nextToken(); !ok {
		return nil, fmt.Errorf("missing user field")
	}
	rawTimestamp, ok := scanner.nextBracketed()
	if !ok {
		return nil, fmt.Errorf("missing timestamp")
	}
	request, ok := scanner.nextQuoted()
	if !ok {
		return nil, fmt.Errorf("missing request")
	}
	statusText, ok := scanner.nextToken()
	if !ok {
		return nil, fmt.Errorf("missing status code")
	}
	bytesText, ok := scanner.nextToken()
	if !ok {
		return nil, fmt.Errorf("missing byte count")
	}
	referer, _ := scanner.nextQuoted()
	userAgent, _ := scanner.nextQuoted()

	status, err := strconv.Atoi(statusText)
	if err != nil {
		return nil, fmt.Errorf("invalid status code %q: %w", statusText, err)
	}

	method, path, protocol := parseRequest(request)
	timestamp, _ := time.Parse("02/Jan/2006:15:04:05 -0700", rawTimestamp)

	return &ErrorLogDetails{
		ClientIP:     clientIP,
		RawTimestamp: rawTimestamp,
		Timestamp:    timestamp,
		Method:       method,
		Path:         path,
		Protocol:     protocol,
		StatusCode:   status,
		Bytes:        bytesText,
		Referer:      referer,
		UserAgent:    userAgent,
		RawLine:      line,
	}, nil
}

// BuildAlertMessage maps parsed nginx details into a Discord rich embed.
func BuildAlertMessage(details *ErrorLogDetails) discordwebhook.Message {
	status := fmt.Sprintf("%d", details.StatusCode)
	if statusText := http.StatusText(details.StatusCode); statusText != "" {
		status = fmt.Sprintf("%d %s", details.StatusCode, statusText)
	}

	timestamp := details.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}

	return discordwebhook.Message{
		Embeds: []discordwebhook.Embed{
			{
				Title:       "Nginx 5xx error detected",
				Description: "A server error response was observed in the nginx access log.",
				Color:       0xd7263d,
				Timestamp:   timestamp.UTC().Format(time.RFC3339),
				Fields: []discordwebhook.EmbedField{
					{Name: "Status", Value: status, Inline: true},
					{Name: "Client IP", Value: fallback(details.ClientIP, "unknown"), Inline: true},
					{Name: "Request", Value: formatRequest(details), Inline: false},
					{Name: "User-Agent", Value: truncate(fallback(details.UserAgent, "-"), MaxUserAgentLength), Inline: false},
				},
				Footer: &discordwebhook.EmbedFooter{Text: "nginx monitor"},
			},
		},
	}
}

func (m *NginxMonitor) shouldSend(details *ErrorLogDetails) bool {
	now := m.config.Clock()
	key := details.deduplicationKey()

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config.DeduplicationWindow > 0 {
		if last, ok := m.lastSent[key]; ok && now.Sub(last) < m.config.DeduplicationWindow {
			return false
		}
	}

	if m.config.MaxAlertsPerWindow > 0 && m.config.RateLimitWindow > 0 {
		if m.alertWindowStart.IsZero() || now.Sub(m.alertWindowStart) >= m.config.RateLimitWindow {
			m.alertWindowStart = now
			m.alertCount = 0
		}
		if m.alertCount >= m.config.MaxAlertsPerWindow {
			return false
		}
		m.alertCount++
	}

	m.lastSent[key] = now
	return true
}

func (d *ErrorLogDetails) deduplicationKey() string {
	return strings.Join([]string{
		d.ClientIP,
		d.Method,
		d.Path,
		strconv.Itoa(d.StatusCode),
	}, "|")
}

func normalizeConfig(config Config) Config {
	if config.PollInterval <= 0 {
		config.PollInterval = DefaultPollInterval
	}
	if config.RateLimitWindow <= 0 {
		config.RateLimitWindow = DefaultRateLimitWindow
	}
	if config.MaxAlertsPerWindow == 0 {
		config.MaxAlertsPerWindow = DefaultMaxAlertsPerWindow
	}
	if config.DeduplicationWindow == 0 {
		config.DeduplicationWindow = DefaultDeduplicationWindow
	} else if config.DeduplicationWindow < 0 {
		config.DeduplicationWindow = 0
	}
	if config.LineParser == nil {
		config.LineParser = ParseNginxLogLine
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	return config
}

func durationFromEnv(name string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return duration
}

func intFromEnv(name string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func openLogForTail(path string, startAtEnd bool) (*os.File, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	if !startAtEnd {
		return file, 0, nil
	}
	offset, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	return file, offset, nil
}

func logWasRotated(file *os.File, path string, offset int64) (bool, error) {
	fileInfo, err := file.Stat()
	if err != nil {
		return true, err
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if !os.SameFile(fileInfo, pathInfo) {
		return true, nil
	}
	return pathInfo.Size() < offset, nil
}

func wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func parseRequest(request string) (string, string, string) {
	parts := strings.Fields(request)
	if len(parts) == 0 {
		return "", "", ""
	}
	if len(parts) == 1 {
		return parts[0], "", ""
	}
	if len(parts) == 2 {
		return parts[0], parts[1], ""
	}
	return parts[0], parts[1], parts[2]
}

func formatRequest(details *ErrorLogDetails) string {
	request := strings.TrimSpace(strings.Join([]string{details.Method, details.Path, details.Protocol}, " "))
	return fallback(request, "-")
}

func fallback(value, fallbackValue string) string {
	if strings.TrimSpace(value) == "" {
		return fallbackValue
	}
	return value
}

func truncate(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	if max <= 3 {
		return value[:max]
	}
	return value[:max-3] + "..."
}

type logScanner struct {
	line string
	pos  int
}

func newLogScanner(line string) *logScanner {
	return &logScanner{line: line}
}

func (s *logScanner) nextToken() (string, bool) {
	s.skipSpaces()
	if s.pos >= len(s.line) {
		return "", false
	}
	start := s.pos
	for s.pos < len(s.line) && s.line[s.pos] != ' ' && s.line[s.pos] != '\t' {
		s.pos++
	}
	return s.line[start:s.pos], true
}

func (s *logScanner) nextBracketed() (string, bool) {
	s.skipSpaces()
	if s.pos >= len(s.line) || s.line[s.pos] != '[' {
		return "", false
	}
	s.pos++
	start := s.pos
	for s.pos < len(s.line) && s.line[s.pos] != ']' {
		s.pos++
	}
	if s.pos >= len(s.line) {
		return "", false
	}
	value := s.line[start:s.pos]
	s.pos++
	return value, true
}

func (s *logScanner) nextQuoted() (string, bool) {
	s.skipSpaces()
	if s.pos >= len(s.line) || s.line[s.pos] != '"' {
		return "", false
	}
	s.pos++
	var builder strings.Builder
	for s.pos < len(s.line) {
		ch := s.line[s.pos]
		s.pos++
		if ch == '\\' && s.pos < len(s.line) {
			builder.WriteByte(s.line[s.pos])
			s.pos++
			continue
		}
		if ch == '"' {
			return builder.String(), true
		}
		builder.WriteByte(ch)
	}
	return "", false
}

func (s *logScanner) skipSpaces() {
	for s.pos < len(s.line) && (s.line[s.pos] == ' ' || s.line[s.pos] == '\t') {
		s.pos++
	}
}
