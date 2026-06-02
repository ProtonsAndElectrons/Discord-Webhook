# Discord-Webhook

Small Go utilities for sending Discord webhook messages and monitoring nginx
access logs for server errors.

## Nginx 5xx monitor

The monitor tails an nginx access log, parses common combined-log-format lines,
and sends a Discord rich embed whenever a response has a status code from 500 to
599. It includes basic duplicate suppression and a per-window alert limit so a
backend outage does not spam the webhook.

Configuration is read from environment variables:

| Variable | Description | Default |
| --- | --- | --- |
| `DISCORD_WEBHOOK_URL` | Discord incoming webhook URL | required |
| `NGINX_LOG_FILE` | Path to the nginx access log | required |
| `NGINX_MONITOR_POLL_INTERVAL` | Poll interval for new log lines | `1s` |
| `NGINX_MONITOR_RATE_LIMIT_WINDOW` | Rate-limit window duration | `1m` |
| `NGINX_MONITOR_MAX_ALERTS` | Maximum alerts per window | `10` |
| `NGINX_MONITOR_DEDUP_WINDOW` | Suppress duplicate IP/method/path/status alerts | `1m` |

Run it with:

```bash
DISCORD_WEBHOOK_URL="https://discord.com/api/webhooks/..." \
NGINX_LOG_FILE="/var/log/nginx/access.log" \
go run .
```

The parser and monitor are also available as Go packages:

```go
monitor := monitor.NewNginxMonitor(monitor.Config{
    LogFilePath: "/var/log/nginx/access.log",
    WebhookURL:  "https://discord.com/api/webhooks/...",
})
```
