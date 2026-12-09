package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
)

const (
	ErrAuthRequired  = "authentication required"
	ErrDBUnavailable = "service temporarily unavailable"
	ErrInvalidReq    = "invalid request body"
	ErrNotFound      = "resource not found"
)

type APIResponse struct {
	Success   bool                   `json:"success"`
	Data      interface{}            `json:"data,omitempty"`
	Error     string                 `json:"error,omitempty"`
	Code      string                 `json:"code,omitempty"`
	Params    map[string]interface{} `json:"params,omitempty"`
	Retryable *bool                  `json:"retryable,omitempty"`
	Meta      *Meta                  `json:"meta,omitempty"`
}

func BoolPtr(v bool) *bool { return &v }

type Meta struct {
	Total   int `json:"total,omitempty"`
	Page    int `json:"page,omitempty"`
	PerPage int `json:"per_page,omitempty"`
}

func JSON(w http.ResponseWriter, status int, resp APIResponse) {
	if !resp.Success && resp.Code == "" {
		resp.Code = codeForMessage(resp.Error)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		slog.Error("json encode response failed", "error", err, "status", status)
	}
}

func OK(w http.ResponseWriter, data interface{}) {
	JSON(w, http.StatusOK, APIResponse{Success: true, Data: data})
}

func Created(w http.ResponseWriter, data interface{}) {
	JSON(w, http.StatusCreated, APIResponse{Success: true, Data: data})
}

func Accepted(w http.ResponseWriter, data interface{}) {
	JSON(w, http.StatusAccepted, APIResponse{Success: true, Data: data})
}

func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func BadRequest(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusBadRequest, APIResponse{Success: false, Error: msg})
}

func NotFound(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusNotFound, APIResponse{Success: false, Error: msg})
}

func InternalError(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusInternalServerError, APIResponse{Success: false, Error: msg})
}

func logAndRespond(w http.ResponseWriter, err error, statusCode int, userMsg string) {
	logAndRespondRetryable(w, err, statusCode, userMsg, nil)
}

func logAndRespondRetryable(w http.ResponseWriter, err error, statusCode int, userMsg string, retryable *bool) {
	slog.Error(userMsg, "error", err)
	JSON(w, statusCode, APIResponse{Success: false, Error: userMsg, Retryable: retryable})
}

func Unauthorized(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusUnauthorized, APIResponse{Success: false, Error: msg})
}

func Forbidden(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusForbidden, APIResponse{Success: false, Error: msg})
}

func ServiceUnavailable(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusServiceUnavailable, APIResponse{Success: false, Error: msg})
}

func NotImplemented(w http.ResponseWriter, msg string) {
	JSON(w, http.StatusNotImplemented, APIResponse{Success: false, Error: msg})
}

func TooManyRequests(w http.ResponseWriter) {
	JSON(w, http.StatusTooManyRequests, APIResponse{
		Success:   false,
		Error:     "rate limit exceeded",
		Retryable: BoolPtr(true),
	})
}

func TooManyRequestsAfterSeconds(w http.ResponseWriter, seconds int) {
	if seconds <= 0 {
		TooManyRequests(w)
		return
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	JSON(w, http.StatusTooManyRequests, APIResponse{
		Success:   false,
		Error:     "rate limit exceeded",
		Code:      CodeRateLimited,
		Params:    map[string]interface{}{"retry_after_seconds": seconds},
		Retryable: BoolPtr(true),
	})
}

func DecodeJSON(w http.ResponseWriter, r *http.Request, v interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	return json.NewDecoder(r.Body).Decode(v)
}
