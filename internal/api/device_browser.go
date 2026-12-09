package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const deviceBrowserTimeout = 45 * time.Second

type browserOpRequest struct {
	Op        string         `json:"op"`
	Params    map[string]any `json:"params,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
}

type browserTraceEvent struct {
	Phase     string `json:"phase"`
	Action    string `json:"action"`
	Target    string `json:"target,omitempty"`
	Detail    string `json:"detail,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
	At        int64  `json:"at,omitempty"`
}

type deviceBrowserResult struct {
	Result map[string]any      `json:"result,omitempty"`
	Events []browserTraceEvent `json:"events,omitempty"`
}

func encodeBrowserOp(req browserOpRequest) (deviceOpRequest, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return deviceOpRequest{}, fmt.Errorf("encode browser op: %w", err)
	}
	return deviceOpRequest{Op: "browser", DataB64: base64.StdEncoding.EncodeToString(raw)}, nil
}

func decodeBrowserResult(resp deviceOpResponse) (deviceBrowserResult, error) {
	if !resp.OK && resp.Error != "" {
		return deviceBrowserResult{}, errors.New(resp.Error)
	}
	raw, err := base64.StdEncoding.DecodeString(resp.DataB64)
	if err != nil {
		return deviceBrowserResult{}, fmt.Errorf("decode browser result: %w", err)
	}
	var out deviceBrowserResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return deviceBrowserResult{}, fmt.Errorf("parse browser result: %w", err)
	}
	return out, nil
}

func callDeviceBrowser(
	ctx context.Context, tenant, user, device string, req browserOpRequest,
) (deviceBrowserResult, error) {
	if strings.TrimSpace(req.Op) == "" {
		return deviceBrowserResult{}, errors.New("browser op is required")
	}
	opReq, err := encodeBrowserOp(req)
	if err != nil {
		return deviceBrowserResult{}, err
	}

	callCtx, cancel := context.WithTimeout(ctx, deviceBrowserTimeout)
	defer cancel()

	resp, err := deviceHubSingleton.Call(callCtx, tenant, user, device, opReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return deviceBrowserResult{}, fmt.Errorf(
				"device browser timeout after %s: the desktop client did not respond",
				deviceBrowserTimeout)
		}
		return deviceBrowserResult{}, err
	}
	return decodeBrowserResult(resp)
}

func DeviceBrowserHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/v1/device-browser/")
		if rest == r.URL.Path || rest == "" {
			http.NotFound(w, r)
			return
		}
		proj, ok := deviceProjectByID(r.Context(), rest)
		if !ok || proj.Provider != smProviderClient || proj.DeviceID == "" {
			JSONWithCode(w, http.StatusConflict, "browser_device_unavailable", nil,
				"project is not backed by a desktop client; browser tools need a client device")
			return
		}

		var body struct {
			Op        string         `json:"op"`
			Params    map[string]any `json:"params"`
			SessionID string         `json:"session_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			JSONWithCode(w, http.StatusBadRequest, "invalid_body", nil, "invalid JSON body")
			return
		}

		result, err := callDeviceBrowser(r.Context(), proj.Tenant, proj.User, proj.DeviceID,
			browserOpRequest{Op: body.Op, Params: body.Params, SessionID: body.SessionID})
		if err != nil {
			JSONWithCode(w, http.StatusBadGateway, "browser_device_call_failed", nil, err.Error())
			return
		}
		OK(w, result)
	}
}
