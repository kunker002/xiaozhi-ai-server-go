// Package kaggle is a small client for the Kaggle public API (the endpoints the official
// kaggle CLI uses) plus helpers to push and run the speech notebook.
package kaggle

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const DefaultBaseURL = "https://api.kaggle.com/v1"

// Client talks to the Kaggle API. Key is either a new-style API token (KGAT_…, sent as a
// bearer token) or a legacy kaggle.json key (sent with the username as basic auth).
type Client struct {
	BaseURL  string
	Username string
	Key      string
	HTTP     *http.Client
}

func NewClient(username, key string) *Client {
	return &Client{BaseURL: DefaultBaseURL, Username: username, Key: key, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// APIError is an error answer from Kaggle.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Kaggle 认证失败，请检查用户名和 API Key"
	case http.StatusForbidden:
		return "Kaggle 拒绝访问（403）：" + e.Message
	}
	return fmt.Sprintf("Kaggle API %d: %s", e.Status, e.Message)
}

func (c *Client) auth(req *http.Request) {
	if strings.HasPrefix(c.Key, "KGAT_") {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	} else {
		req.SetBasicAuth(c.Username, c.Key)
	}
	req.Header.Set("User-Agent", "xiaozhi-ai-server-go")
}

// call POSTs a JSON request to /{service}/{method}.
func (c *Client) call(ctx context.Context, service, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/"+service+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	c.auth(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var e struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &e)
	if resp.StatusCode >= 400 || e.Code >= 400 {
		st := resp.StatusCode
		if st < 400 {
			st = e.Code
		}
		msg := e.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
			if len(msg) > 300 {
				msg = msg[:300]
			}
		}
		return &APIError{Status: st, Message: msg}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// netErr drops the request URL from transport errors.
func netErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("无法连接 Kaggle API：%w", err)
}

const kernels = "kernels.KernelsApiService"

// SaveKernelRequest pushes a new version of a notebook and (by default) runs it.
type SaveKernelRequest struct {
	Slug                  string   `json:"slug"` // owner/kernel-slug
	NewTitle              string   `json:"newTitle,omitempty"`
	Text                  string   `json:"text"`
	Language              string   `json:"language"`
	KernelType            string   `json:"kernelType"`
	IsPrivate             bool     `json:"isPrivate"`
	EnableGPU             bool     `json:"enableGpu"`
	EnableInternet        bool     `json:"enableInternet"`
	MachineShape          string   `json:"machineShape,omitempty"`
	SessionTimeoutSeconds int      `json:"sessionTimeoutSeconds,omitempty"`
	DatasetDataSources    []string `json:"datasetDataSources"`
	KernelDataSources     []string `json:"kernelDataSources"`
	CompetitionSources    []string `json:"competitionDataSources"`
	ModelDataSources      []string `json:"modelDataSources"`
	CategoryIDs           []string `json:"categoryIds"`
}

type SaveKernelResponse struct {
	Ref           string `json:"ref"`
	URL           string `json:"url"`
	VersionNumber int    `json:"versionNumber"`
	Error         string `json:"error"`
	KernelID      int64  `json:"kernelId"`
}

func (c *Client) SaveKernel(ctx context.Context, r *SaveKernelRequest) (*SaveKernelResponse, error) {
	for _, l := range []*[]string{&r.DatasetDataSources, &r.KernelDataSources, &r.CompetitionSources, &r.ModelDataSources, &r.CategoryIDs} {
		if *l == nil {
			*l = []string{}
		}
	}
	var out SaveKernelResponse
	if err := c.call(ctx, kernels, "SaveKernel", r, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return &out, fmt.Errorf("Kaggle: %s", out.Error)
	}
	return &out, nil
}

// Kernel session states, as Kaggle names them.
const (
	StatusQueued             = "QUEUED"
	StatusRunning            = "RUNNING"
	StatusComplete           = "COMPLETE"
	StatusError              = "ERROR"
	StatusCancelRequested    = "CANCEL_REQUESTED"
	StatusCancelAcknowledged = "CANCEL_ACKNOWLEDGED"
	StatusNewScript          = "NEW_SCRIPT"
)

type SessionStatus struct {
	Status         string `json:"status"`
	FailureMessage string `json:"failureMessage"`
}

func (c *Client) Status(ctx context.Context, owner, slug string) (*SessionStatus, error) {
	var out SessionStatus
	err := c.call(ctx, kernels, "GetKernelSessionStatus", map[string]string{"userName": owner, "kernelSlug": slug}, &out)
	if err != nil {
		return nil, err
	}
	if out.Status == "" {
		out.Status = StatusQueued
	}
	return &out, nil
}

// Quota is the weekly GPU allowance, in hours.
type Quota struct {
	UsedHours   float64   `json:"used_hours"`
	TotalHours  float64   `json:"total_hours"`
	RefreshTime time.Time `json:"refresh_time,omitempty"`
}

// parseDuration reads protobuf JSON durations such as "3600.5s".
func parseDuration(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64)
	return f
}

func (c *Client) GPUQuota(ctx context.Context) (*Quota, error) {
	var out struct {
		QuotaRefreshTime string `json:"quotaRefreshTime"`
		GPUQuota         struct {
			TimeUsed         string `json:"timeUsed"`
			TotalTimeAllowed string `json:"totalTimeAllowed"`
		} `json:"gpuQuota"`
	}
	if err := c.call(ctx, kernels, "GetAcceleratorQuotaStatistics", map[string]any{}, &out); err != nil {
		return nil, err
	}
	q := &Quota{UsedHours: parseDuration(out.GPUQuota.TimeUsed) / 3600, TotalHours: parseDuration(out.GPUQuota.TotalTimeAllowed) / 3600}
	q.RefreshTime, _ = time.Parse(time.RFC3339Nano, out.QuotaRefreshTime)
	return q, nil
}

// StreamLogs follows a kernel's log. While the session runs Kaggle serves server-sent events
// ({"data": ...} payloads ending with END_OF_LOG); afterwards it returns the stored log as a
// JSON array. onLine is called for every line until the stream ends or ctx is done.
func (c *Client) StreamLogs(ctx context.Context, owner, slug string, onLine func(string)) error {
	u := c.BaseURL + "/kernels/logs/stream/" + url.PathEscape(owner) + "/" + url.PathEscape(slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream, */*")
	c.auth(req)
	client := *c.HTTP
	client.Timeout = 0 // the stream stays open while the session runs; ctx bounds it
	resp, err := client.Do(req)
	if err != nil {
		return netErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{Status: resp.StatusCode, Message: strings.TrimSpace(string(b))}
	}
	emit := func(data string) {
		for _, l := range strings.Split(strings.TrimRight(data, "\n"), "\n") {
			onLine(l)
		}
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "END_OF_LOG" {
				return nil
			}
			var ev struct {
				Data string `json:"data"`
			}
			if json.Unmarshal([]byte(payload), &ev) == nil {
				emit(ev.Data)
			} else {
				emit(payload)
			}
		}
		return sc.Err()
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	var events []struct {
		Data string `json:"data"`
	}
	if json.Unmarshal(body, &events) == nil {
		for _, ev := range events {
			emit(ev.Data)
		}
		return nil
	}
	emit(string(body))
	return nil
}
