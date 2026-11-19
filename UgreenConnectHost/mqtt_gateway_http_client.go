package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

type httpMqttGatewayClient struct {
	baseURL   string
	authToken string
	client    *http.Client
}

func newHTTPMqttGatewayClient(baseURL, authToken string) *httpMqttGatewayClient {
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18092"
	}
	client := newBusinessHTTPClient(5 * time.Second)
	return &httpMqttGatewayClient{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		authToken: strings.TrimSpace(authToken),
		client:    client,
	}
}

func (c *httpMqttGatewayClient) Start(_ context.Context) error { return nil }
func (c *httpMqttGatewayClient) IsEmbedded() bool              { return false }
func (c *httpMqttGatewayClient) Stop(_ context.Context) error  { return nil }

func (c *httpMqttGatewayClient) ResetSessionState(ctx context.Context) error {
	targetURL := c.baseURL + "/v1/resetSessionState"
	httpReq, err := c.newPostRequest(ctx, targetURL, nil)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("reset session state failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("reset session state status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (c *httpMqttGatewayClient) Health(ctx context.Context) (mqttgateway.HealthSnapshot, error) {
	req, err := c.newGetRequest(ctx, c.baseURL+"/healthz")
	if err != nil {
		return mqttgateway.HealthSnapshot{}, err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return mqttgateway.HealthSnapshot{}, fmt.Errorf("health check failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return mqttgateway.HealthSnapshot{}, fmt.Errorf("health status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var health mqttgateway.HealthSnapshot
	if err := json.Unmarshal(body, &health); err != nil {
		return mqttgateway.HealthSnapshot{}, err
	}
	return health, nil
}

func (c *httpMqttGatewayClient) Snapshot(_ context.Context) (mqttgateway.DeviceSnapshot, error) {
	return mqttgateway.DeviceSnapshot{}, errors.New("not implemented for http client")
}

func (c *httpMqttGatewayClient) QueryNEL(ctx context.Context, sn string) ([]string, error) {
	targetURL := c.baseURL + "/v1/nel/" + sn
	req, err := c.newGetRequest(ctx, targetURL)
	if err != nil {
		return nil, err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("query nel status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result struct {
		NELs []string `json:"nels"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return result.NELs, nil
}

func (c *httpMqttGatewayClient) QueryDevices(ctx context.Context, _ bool) (mqttgateway.QueryDevicesResult, error) {
	targetURL := c.baseURL + "/v1/queryDevices"
	req, err := c.newPostRequest(ctx, targetURL, nil)
	if err != nil {
		return mqttgateway.QueryDevicesResult{}, err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return mqttgateway.QueryDevicesResult{}, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return mqttgateway.QueryDevicesResult{}, fmt.Errorf("query devices status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result mqttgateway.QueryDevicesResult
	if err := json.Unmarshal(body, &result); err != nil {
		return mqttgateway.QueryDevicesResult{}, err
	}
	return result, nil
}

func (c *httpMqttGatewayClient) RegisterNEL(ctx context.Context, req mqttgateway.RegisterNELRequest) error {
	raw, _ := json.Marshal(req)
	targetURL := c.baseURL + "/v1/registerNel"

	httpReq, err := c.newPostRequest(ctx, targetURL, raw)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("register nel failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("register nel status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = body
	return nil
}

func (c *httpMqttGatewayClient) SetIdentity(ctx context.Context, req mqttgateway.IdentityRequest) error {
	raw, _ := json.Marshal(req)
	targetURL := c.baseURL + "/v1/identity"

	httpReq, err := c.newPostRequest(ctx, targetURL, raw)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("set identity failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("set identity status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = body
	return nil
}

func (c *httpMqttGatewayClient) SubscribeDevice(ctx context.Context, req mqttgateway.SubscribeDeviceRequest) error {
	raw, _ := json.Marshal(req)
	targetURL := c.baseURL + "/v1/subscribeDevice"

	httpReq, err := c.newPostRequest(ctx, targetURL, raw)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("subscribe device failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("subscribe device status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = body
	return nil
}

func (c *httpMqttGatewayClient) SubmitReturnPath(ctx context.Context, req mqttgateway.ReturnPathRequest) error {
	raw, _ := json.Marshal(req)
	targetURL := c.baseURL + "/v1/returnPath"

	httpReq, err := c.newPostRequest(ctx, targetURL, raw)
	if err != nil {
		return err
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("submit return path failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("submit return path status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = body
	return nil
}

func (c *httpMqttGatewayClient) newGetRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	return req, nil
}

func (c *httpMqttGatewayClient) newPostRequest(ctx context.Context, url string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	return req, nil
}
