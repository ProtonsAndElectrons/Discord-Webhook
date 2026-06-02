package monitor

import (
	"testing"
)

func TestParseLogLine(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		wantStatus int
		wantIP     string
		wantPath   string
		wantErr    bool
	}{
		{
			name:       "Standard 200 OK line",
			line:       `127.0.0.1 - - [10/Oct/2023:13:55:36 +0000] "GET /index.html HTTP/1.1" 200 1024 "-" "Mozilla/5.0"`,
			wantStatus: 200,
			wantIP:     "127.0.0.1",
			wantPath:   "/index.html",
			wantErr:    false,
		},
		{
			name:       "Standard 500 Internal Server Error line",
			line:       `192.168.1.1 - - [10/Oct/2023:13:55:36 +0000] "POST /api/v1/checkout HTTP/1.1" 500 220 "-" "Mozilla/5.0"`,
			wantStatus: 500,
			wantIP:     "192.168.1.1",
			wantPath:   "/api/v1/checkout",
			wantErr:    false,
		},
		{
			name:       "Standard 502 Bad Gateway line",
			line:       `127.0.0.1 - - [10/Oct/2023:13:55:36 +0000] "GET /api/v1/checkout HTTP/1.1" 502 150 "-" "Mozilla/5.0"`,
			wantStatus: 502,
			wantIP:     "127.0.0.1",
			wantPath:   "/api/v1/checkout",
			wantErr:    false,
		},
		{
			name:    "Malformed log line",
			line:    `invalid log line format`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseLogLine(tt.line)
			if (err != nil) != tt.wantErr {
				t.Errorf("ParseLogLine() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr {
				if got.StatusCode != tt.wantStatus {
					t.Errorf("ParseLogLine() StatusCode = %v, want %v", got.StatusCode, tt.wantStatus)
				}
				if got.ClientIP != tt.wantIP {
					t.Errorf("ParseLogLine() ClientIP = %v, want %v", got.ClientIP, tt.wantIP)
				}
				if got.Path != tt.wantPath {
					t.Errorf("ParseLogLine() Path = %v, want %v", got.Path, tt.wantPath)
				}
			}
		})
	}
}

func TestTokenBucket(t *testing.T) {
	tb := NewTokenBucket(10, 2)
	if !tb.Allow() {
		t.Error("Expected first request to be allowed")
	}
	if !tb.Allow() {
		t.Error("Expected second request to be allowed")
	}
	if tb.Allow() {
		t.Error("Expected third request to be blocked (burst limit exceeded)")
	}
}
