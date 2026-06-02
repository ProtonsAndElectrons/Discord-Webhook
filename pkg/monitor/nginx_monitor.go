package monitor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/dashchunggk/Discord-Webhook/discordwebhook"
)

var logRegex = regexp.MustCompile(`^(\S+) \S+ \S+ \[([^\]]+)\] "(\S+) ([^"\s]+)(?: \S+)?" (\d{3}) (\d+|-) "(.*?)" "(.*?)"`)

type ErrorLogDetails struct {
	ClientIP   string
	Timestamp  string
	Method     string
	Path       string
	StatusCode int
	UserAgent  string
}

type TokenBucket struct {
	rate       float64
	capacity   float64
	tokens     float64
	lastRefill time.Time
	mu         sync.Mutex
}

func NewTokenBucket(rate float64, capacity float64) *TokenBucket {
	return &TokenBucket{
	rate:       rate,
	capacity:   capacity,
	tokens:     capacity,
	lastRefill: time.Now(),
	}
}

func (tb *TokenBucket) Allow() bool {
	b.mu.Lock()
	defer tb.mu.Unlock()

	now := time.Now()
	elapsed := now.Sub(tb.lastRefill).Seconds()
	tb.lastRefill = now

	tb.tokens += elapsed * tb.rate
	if tb.tokens > tb.capacity {
		tb.tokens = tb.capacity
	}

	if tb.tokens >= 1.0 {
		tb.tokens -= 1.0
		return true
	}
	return false
}

type NginxMonitor struct {
	LogFilePath string
	WebhookURL  string
	RateLimit   float64
	BurstLimit  float64
	limiter     *TokenBucket
}

func NewNginxMonitor(logPath, webhookURL string, rateLimit, burstLimit float64) *NginxMonitor {
	if rateLimit <= 0 {
		rateLimit = 1.0
	}
	if burstLimit <= 0 {
		burstLimit = 5.0
	}
	return &NginxMonitor{
		LogFilePath: logPath,
		WebhookURL:  webhookURL,
		RateLimit:   rateLimit,
		BurstLimit:  burstLimit,
		limiter:     NewTokenBucket(rateLimit, burstLimit),
	}
}

func ParseLogLine(line string) (*ErrorLogDetails, error) {
	matches := logRegex.FindStringSubmatch(line)
	if matches == nil {
		return nil, fmt.Errorf("log line does not match pattern")
	}

	statusCode, err := strconv.Atoi(matches[5])
	if err != nil {
		return nil, err
	}

	return &ErrorLogDetails{
		ClientIP:   matches[1],
		Timestamp:  matches[2],
		Method:     matches[3],
		Path:       matches[4],
		StatusCode: statusCode,
		UserAgent:  matches[8],
	}, nil
}

func (m *NginxMonitor) StartTailing(ctx context.Context) error {
	lines := make(chan string, 100)
	errChan := make(chan error, 1)

	go func() {
		errChan <- TailFile(ctx, m.LogFilePath, lines)
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-errChan:
			return err
		case line := <-lines:
			details, err := ParseLogLine(line)
			if err != nil {
				continue
			}
			if details.StatusCode >= 500 && details.StatusCode <= 599 {
				if m.limiter.Allow() {
					_ = m.SendAlert(details)
				}
			}
		}
	}
}

func (m *NginxMonitor) SendAlert(details *ErrorLogDetails) error {
	statusText := http.StatusText(details.StatusCode)
	if statusText == "" {
		statusText = "Unknown Error"
	}

	embed := discordwebhook.Embed{
		Title:     ptrString("🔴 Nginx 5xx Error Alert"),
		Color:     ptrInt(16711680), // Red
		Timestamp: ptrString(time.Now().Format(time.RFC3339)),
		Fields: &[]discordwebhook.Field{
			{
				Name:   ptrString("Status Code"),
				Value:  ptrString(fmt.Sprintf("`%d %s`", details.StatusCode, statusText)),
				Inline: ptrBool(true),
			},
			{
				Name:   ptrString("Method & Path"),
				Value:  ptrString(fmt.Sprintf("`%s %s`", details.Method, details.Path)),
				Inline: ptrBool(true),
			},
			{
				Name:   ptrString("Client IP"),
				Value:  ptrString(fmt.Sprintf("`%s`", details.ClientIP)),
				Inline: ptrBool(true),
			},
			{
				Name:   ptrString("Log Timestamp"),
				Value:  ptrString(fmt.Sprintf("`%s`", details.Timestamp)),
				Inline: ptrBool(true),
			},
			{
				Name:   ptrString("User-Agent"),
				Value:  ptrString(truncateString(details.UserAgent, 1024)),
				Inline: ptrBool(false),
			},
			},
	}

	message := discordwebhook.Message{
		Embeds: &[]discordwebhook.Embed{embed},
	}

	return discordwebhook.SendMessage(m.WebhookURL, message)
}

func TailFile(ctx context.Context, filePath string, lines chan<- string) error {
	var file *os.File
	var err error
	var fi os.FileInfo

	openFile := func() error {
		file, err = os.Open(filePath)
		if err != nil {
			return err
		}
		fi, err = file.Stat()
		if err != nil {
			file.Close()
			return err
		}
		_, err = file.Seek(0, io.SeekEnd)
		if err != nil {
			file.Close()
			return err
		}
		return nil
	}

	if err := openFile(); err != nil {
		return err
	}
	defer func() {
		if file != nil {
			file.Close()
		}
	}()

	reader := bufio.NewReader(file)
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, err := reader.ReadString('\n')
		if err == nil {
			lines <- line
			continue
		}

		if err == io.EOF {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				currentFi, err := os.Stat(filePath)
				if err != nil {
					continue
				}
				sameFile := os.SameFile(fi, currentFi)
				if !sameFile || currentFi.Size() < fi.Size() {
					file.Close()
					file, err = os.Open(filePath)
					if err != nil {
						time.Sleep(1 * time.Second)
						continue
					}
					fi, err = file.Stat()
					if err != nil {
						file.Close()
						time.Sleep(1 * time.Second)
						continue
					}
					reader = bufio.NewReader(file)
				}
			}
		} else {
			time.Sleep(1 * time.Second)
		}
	}
}

func ptrString(s string) *string {
	return &s
}

func ptrInt(i int) *int {
	return &i
}

func ptrBool(b bool) *bool {
	return &b
}

func truncateString(s string, maxLen int) string {
	if len(s) > maxLen {
		return s[:maxLen-3] + "..."
	}
	return s
}
