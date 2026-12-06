package lootsplit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// CloudSession holds the server-issued live session identifiers and the secret ingest token
// kept strictly in memory by the Go client process that created the session.
type CloudSession struct {
	SessionID   string `json:"session_id"`
	AdminURL    string `json:"admin_url"`
	ViewerURL   string `json:"viewer_url"`
	IngestToken string `json:"ingest_token"`
	ExpiresAt   string `json:"expires_at"`
}

// CloudSyncClient synchronizes local ChestTracker state to the AEGIS Lootsplit web server.
type CloudSyncClient struct {
	baseURL string
	http    *http.Client
	session CloudSession
}

// Session returns the active CloudSession metadata.
func (c *CloudSyncClient) Session() CloudSession {
	return c.session
}

// CreateCloudSession contacts baseURL to create a new live lootsplit session.
// Retries once after a brief delay on transient transport/5xx failures.
func CreateCloudSession(ctx context.Context, baseURL string, clientMeta map[string]any) (*CloudSyncClient, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil, errors.New("empty API base URL")
	}
	httpClient := &http.Client{Timeout: 5 * time.Second}
	bodyBytes, err := json.Marshal(map[string]any{
		"client_meta": clientMeta,
	})
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, trimmed+"/api/lootsplit/live/sessions", bytes.NewReader(bodyBytes))
		if reqErr != nil {
			cancel()
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			cancel()
			lastErr = doErr
			continue
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("server HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("create session HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}

		var sess CloudSession
		if err := json.Unmarshal(respBody, &sess); err != nil {
			return nil, fmt.Errorf("invalid create session response: %w", err)
		}
		if sess.SessionID == "" || sess.AdminURL == "" || sess.ViewerURL == "" || sess.IngestToken == "" {
			return nil, errors.New("incomplete session response from server")
		}
		return &CloudSyncClient{
			baseURL: trimmed,
			http:    &http.Client{Timeout: 8 * time.Second},
			session: sess,
		}, nil
	}
	return nil, lastErr
}

type syncEpochResponse struct {
	OK         bool `json:"ok"`
	ClearEpoch int  `json:"clear_epoch"`
}

// PushSnapshot uploads the current tracker snapshot using the exclusive Bearer ingest token.
func (c *CloudSyncClient) PushSnapshot(ctx context.Context, payload CloudIngestPayload) (int, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	backoffs := []time.Duration{0, 300 * time.Millisecond, 800 * time.Millisecond, 1500 * time.Millisecond}
	var lastErr error
	for attempt, wait := range backoffs {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(wait):
			}
		}
		endpoint := fmt.Sprintf("%s/api/lootsplit/live/sessions/%s/ingest", c.baseURL, c.session.SessionID)
		res, status, err := c.postWithBearer(ctx, endpoint, bodyBytes)
		if err == nil {
			return res.ClearEpoch, nil
		}
		lastErr = err
		if status >= 400 && status < 500 {
			return 0, err
		}
	}
	return 0, lastErr
}

// Heartbeat notifies the server that this Go client instance is still alive.
func (c *CloudSyncClient) Heartbeat(ctx context.Context) (int, error) {
	endpoint := fmt.Sprintf("%s/api/lootsplit/live/sessions/%s/heartbeat", c.baseURL, c.session.SessionID)
	res, _, err := c.postWithBearer(ctx, endpoint, []byte(`{}`))
	return res.ClearEpoch, err
}

// Disconnect marks the Go client offline on graceful shutdown while preserving chest data.
func (c *CloudSyncClient) Disconnect(ctx context.Context) error {
	endpoint := fmt.Sprintf("%s/api/lootsplit/live/sessions/%s/disconnect", c.baseURL, c.session.SessionID)
	_, _, err := c.postWithBearer(ctx, endpoint, []byte(`{}`))
	return err
}

func (c *CloudSyncClient) postWithBearer(ctx context.Context, endpoint string, body []byte) (syncEpochResponse, int, error) {
	var out syncEpochResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return out, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.session.IngestToken)

	resp, err := c.http.Do(req)
	if err != nil {
		return out, 0, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return out, resp.StatusCode, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out, resp.StatusCode, nil
}

// RunSyncLoop debounces tracker mutations to /ingest, sends periodic heartbeats,
// and cleanly disconnects when ctx is canceled.
func (c *CloudSyncClient) RunSyncLoop(ctx context.Context, tracker *ChestTracker, capStatus CaptureStatus) {
	localClearEpoch := 0
	lastPushedRev := uint64(0)
	dirty := true
	var dirtySince time.Time
	lastPushAt := time.Now()
	lastHeartbeatAt := time.Now()

	// Initial push so capture diagnostics and any preloaded demo chest appear immediately.
	if serverEpoch, err := c.PushSnapshot(ctx, tracker.ExportCloudPayload(capStatus, localClearEpoch)); err != nil {
		log.Printf("[Aegis Lootsplit] İlk bulut senkronizasyonu başarısız: %v", err)
	} else {
		lastPushedRev = tracker.Revision()
		dirty = false
		lastPushAt = time.Now()
		lastHeartbeatAt = lastPushAt
		if serverEpoch > localClearEpoch {
			tracker.Clear()
			localClearEpoch = serverEpoch
			lastPushedRev = tracker.Revision()
		}
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			discCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = c.Disconnect(discCtx)
			cancel()
			return
		case <-ticker.C:
			curRev := tracker.Revision()
			if curRev != lastPushedRev {
				if !dirty {
					dirty = true
					dirtySince = time.Now()
				}
			}

			if dirty && time.Since(dirtySince) >= 250*time.Millisecond {
				payload := tracker.ExportCloudPayload(capStatus, localClearEpoch)
				serverEpoch, err := c.PushSnapshot(ctx, payload)
				if err != nil {
					log.Printf("[Aegis Lootsplit] Senkronizasyon uyarısı: %v", err)
				} else {
					lastPushedRev = payload.Revision
					dirty = false
					lastPushAt = time.Now()
					lastHeartbeatAt = lastPushAt
					if serverEpoch > localClearEpoch {
						tracker.Clear()
						localClearEpoch = serverEpoch
						lastPushedRev = tracker.Revision()
					}
				}
				continue
			}

			if time.Since(lastHeartbeatAt) >= 15*time.Second && time.Since(lastPushAt) >= 15*time.Second {
				serverEpoch, err := c.Heartbeat(ctx)
				lastHeartbeatAt = time.Now()
				if err == nil && serverEpoch > localClearEpoch {
					tracker.Clear()
					localClearEpoch = serverEpoch
					lastPushedRev = tracker.Revision()
				}
			}
		}
	}
}
