package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var webhookHTTPClient = &http.Client{Timeout: 8 * time.Second}

// notifyRemoteWebhooks asynchronously dispatches configured desktop webhooks
// for permission approval requests or turn completions.
func (rm *RemoteManager) notifyRemoteWebhooks(eventKind, conversationID, convTitle, detail string) {
	s := rm.h.getSettings().Remote
	if len(s.Webhooks) == 0 {
		return
	}
	deviceName := rm.deviceName()
	deepLink := rm.webhookDeepLink(conversationID)

	for _, wh := range s.Webhooks {
		if !wh.Enabled || strings.TrimSpace(wh.URL) == "" {
			continue
		}
		if eventKind == "need_you" && !wh.OnNeedYou {
			continue
		}
		if eventKind == "turn_done" && !wh.OnTurnDone {
			continue
		}
		whCopy := wh
		go func() {
			title, body := buildWebhookCopy(eventKind, deviceName, convTitle, detail, whCopy.IncludeDetails)
			_ = sendRemoteWebhook(context.Background(), whCopy, title, body, deepLink)
		}()
	}
}

func buildWebhookCopy(eventKind, deviceName, convTitle, detail string, includeDetails bool) (string, string) {
	if eventKind == "need_you" {
		title := fmt.Sprintf("x-chat · %s 需要确认", deviceName)
		if !includeDetails {
			return title, "有待审批的 Agent 权限请求，请前往确认。"
		}
		parts := []string{}
		if convTitle != "" {
			parts = append(parts, convTitle)
		}
		if detail != "" {
			parts = append(parts, detail)
		}
		if len(parts) == 0 {
			return title, "Agent 正在等待你的权限确认。"
		}
		return title, strings.Join(parts, " · ")
	}
	title := fmt.Sprintf("x-chat · %s 任务已完成", deviceName)
	if !includeDetails {
		return title, "对话轮次已结束，可查看结果。"
	}
	if detail != "" {
		return title, detail
	}
	if convTitle != "" {
		return title, convTitle
	}
	return title, "对话轮次已结束。"
}

// TestWebhook sends a synthetic test notification to verify connectivity and formatting.
func (rm *RemoteManager) TestWebhook(ctx context.Context, wh RemoteWebhook) error {
	if strings.TrimSpace(wh.URL) == "" {
		return errors.New("请填写 Webhook 地址")
	}
	title := fmt.Sprintf("x-chat · %s 通知测试", rm.deviceName())
	body := "如果你看到这条消息，说明远程审批通知已配置成功。"
	return sendRemoteWebhook(ctx, wh, title, body, rm.webhookDeepLink(""))
}

// webhookDeepLink points a notification at this machine, so tapping it opens the
// control-plane page — the configured custom domain or the hosted client — with
// the host already selected. An empty conversationID yields the machine landing page.
func (rm *RemoteManager) webhookDeepLink(conversationID string) string {
	base := rm.webAppBaseURL()
	if base == "" {
		return ""
	}
	q := url.Values{}
	q.Set("host", rm.deviceID)
	if conversationID != "" {
		q.Set("conv", conversationID)
	}
	return base + "/?" + q.Encode()
}

func sendRemoteWebhook(ctx context.Context, wh RemoteWebhook, title, body, deepLink string) error {
	target := strings.TrimSpace(wh.URL)
	if target == "" {
		return errors.New("webhook url is empty")
	}
	preset := strings.ToLower(strings.TrimSpace(wh.Preset))
	var req *http.Request
	var err error

	switch preset {
	case "bark":
		payload := map[string]any{
			"title": title,
			"body":  body,
			"group": "x-chat",
		}
		if deepLink != "" {
			payload["url"] = deepLink
		}
		req, err = newJSONPost(ctx, target, payload)
	case "ntfy":
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(body))
		if err == nil {
			req.Header.Set("Title", title)
			if deepLink != "" {
				req.Header.Set("Click", deepLink)
			}
			if tok := strings.TrimSpace(wh.Secret); tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
		}
	case "feishu":
		text := title + "\n" + body
		if deepLink != "" {
			text += "\n" + deepLink
		}
		req, err = newJSONPost(ctx, target, map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		})
	case "dingtalk":
		text := title + "\n" + body
		if deepLink != "" {
			text += "\n" + deepLink
		}
		req, err = newJSONPost(ctx, target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
	case "wecom":
		text := title + "\n" + body
		if deepLink != "" {
			text += "\n" + deepLink
		}
		req, err = newJSONPost(ctx, target, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
	case "telegram":
		text := title + "\n" + body
		if deepLink != "" {
			text += "\n" + deepLink
		}
		payload := map[string]any{"text": text}
		if chatID := strings.TrimSpace(wh.Secret); chatID != "" {
			payload["chat_id"] = chatID
		}
		req, err = newJSONPost(ctx, target, payload)
	default: // custom JSON
		payload := map[string]any{
			"title":     title,
			"body":      body,
			"url":       deepLink,
			"timestamp": time.Now().UnixMilli(),
		}
		req, err = newJSONPost(ctx, target, payload)
		if err == nil && strings.TrimSpace(wh.Secret) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(wh.Secret))
		}
	}
	if err != nil {
		return err
	}

	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook 返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func newJSONPost(ctx context.Context, target string, payload any) (*http.Request, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}
