// Package center implements the connector's HTTPS calls to the center.
package center

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	HeartbeatTimeout = 10 * time.Second
	RedeemTimeout    = 15 * time.Second
	IngestTimeout    = 60 * time.Second
	maxResponseBytes = 8 * 1024 * 1024
)

// UnavailableError means the center could not be reached or its response was unusable.
type UnavailableError struct {
	Code string
}

func (e *UnavailableError) Error() string {
	if e.Code != "" {
		return "center request failed: " + e.Code
	}
	return "center request failed"
}

// Response is a non-2xx or 2xx response returned for caller-side problem mapping.
type Response struct {
	Status int
	Body   []byte
}

// Client is a minimal connector-protocol client.
type Client struct {
	baseURL    *url.URL
	credential string
	httpClient *http.Client
}

// New builds a client. caCertFile may be empty to use the system trust store.
func New(centerURL, caCertFile, credential string) (*Client, error) {
	base, err := url.Parse(centerURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, errors.New("center_url must be an https URL")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caCertFile != "" {
		pem, err := os.ReadFile(caCertFile)
		if err != nil {
			return nil, fmt.Errorf("read center CA: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("center CA file contains no certificates")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	return &Client{
		baseURL:    base,
		credential: credential,
		httpClient: &http.Client{Transport: transport},
	}, nil
}

// Heartbeat reports connector liveness and fetch information.
func (c *Client) Heartbeat(ctx context.Context, body any, requestID string) (*Response, error) {
	return c.post(ctx, "/api/v1/connector/heartbeat", body, requestID, map[string]string{
		"X-Feedstock-Connector-Token": c.credential,
	}, HeartbeatTimeout)
}

// Ingest submits a snapshot manifest with a user PAT.
func (c *Client) Ingest(ctx context.Context, manifest any, pat, requestID string) (*Response, error) {
	return c.post(ctx, "/api/v1/connector/ingest", manifest, requestID, map[string]string{
		"Authorization":               "Bearer " + pat,
		"X-Feedstock-Connector-Token": c.credential,
	}, IngestTimeout)
}

// Redeem redeems a one-time fetch ticket.
func (c *Client) Redeem(ctx context.Context, request any, requestID string) (*Response, error) {
	return c.post(ctx, "/api/v1/connector/tickets/redeem", request, requestID, map[string]string{
		"X-Feedstock-Connector-Token": c.credential,
	}, RedeemTimeout)
}

func (c *Client) post(ctx context.Context, suffix string, payload any, requestID string, headers map[string]string, timeout time.Duration) (*Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &UnavailableError{Code: "invalid_payload"}
	}
	target := *c.baseURL
	target.Path = strings.TrimRight(target.Path, "/") + suffix
	target.RawQuery = ""
	target.Fragment = ""
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &UnavailableError{Code: "invalid_request"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-Id", requestID)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return nil, &UnavailableError{Code: "timeout"}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, &UnavailableError{Code: "timeout"}
		}
		return nil, &UnavailableError{}
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxResponseBytes+1)
	data, readErr := io.ReadAll(limited)
	if readErr != nil {
		return nil, &UnavailableError{}
	}
	if len(data) > maxResponseBytes {
		return nil, &UnavailableError{Code: "response_too_large"}
	}
	return &Response{Status: resp.StatusCode, Body: data}, nil
}
