package api

import (
	"net/http"
	"strings"
)

const (
	CodeAuthRequired                    = "auth_required"
	CodeForbidden                       = "forbidden"
	CodeInvalidRequest                  = "invalid_request"
	CodeNotFound                        = "not_found"
	CodeRateLimited                     = "rate_limited"
	CodeQuotaExceeded                   = "quota_exceeded"
	CodeInsufficientCredits             = "insufficient_credits"
	CodeServiceUnavailable              = "service_unavailable"
	CodeInternal                        = "internal_error"
	CodeRequestFailed                   = "request_failed"
	CodeSessionBusy                     = "session_busy"
	CodeExportTooManyRows               = "export_too_many_rows"
	CodeExportRangeTooWide              = "export_range_too_wide"
	CodeInvoiceAlreadyRequested         = "invoice_already_requested"
	CodeInvoiceAlreadyReviewed          = "invoice_already_reviewed"
	CodeModelNotAllowed                 = "model_not_allowed"
	CodeProjectRootUnavailable          = "project_root_unavailable"
	CodeFileTooLarge                    = "file_too_large"
	CodeShareRevoked                    = "share_revoked"
	CodeShareExpired                    = "share_expired"
	CodeSharePasswordRequired           = "share_password_required"
	CodeShareViewLimit                  = "share_view_limit"
	CodeShareLocked                     = "share_locked"
	CodeGitBusy                         = "git_busy"
	CodeGitNotRepo                      = "git_not_repo"
	CodeGitClientUnsupported            = "git_client_unsupported"
	CodeGitDirty                        = "git_dirty"
	CodeGitCredentialNotFound           = "git_credential_not_found"
	CodeGitCredentialHostMismatch       = "git_credential_host_mismatch"
	CodeGitCredentialKindUnsupported    = "git_credential_kind_unsupported"
	CodeGitCredentialProjectForbidden   = "git_credential_project_forbidden"
	CodeGitCredentialHostKeyUnavailable = "git_credential_host_key_unavailable"
	CodeGitDetachedHead                 = "git_detached_head"
	CodeGitRemoteMissing                = "git_remote_missing"
	CodeGitRemoteInvalid                = "git_remote_invalid"
	CodeGitPushFailed                   = "git_push_failed"
	CodeGitPRUnsupported                = "git_pr_unsupported"
	CodeGitProviderFailed               = "git_provider_failed"
	CodeIMConnectionNotFound            = "im_connection_not_found"
)

var knownMessageCodes = map[string]string{
	strings.ToLower(ErrAuthRequired):        CodeAuthRequired,
	strings.ToLower(ErrDBUnavailable):       CodeServiceUnavailable,
	strings.ToLower(ErrInvalidReq):          CodeInvalidRequest,
	strings.ToLower(ErrNotFound):            CodeNotFound,
	"rate limit exceeded":                   CodeRateLimited,
	"tenant token quota exceeded":           CodeQuotaExceeded,
	"tenant concurrency quota exhausted":    CodeQuotaExceeded,
	"insufficient permissions":              CodeForbidden,
	"insufficient enterprise permissions":   CodeForbidden,
	"task already running for this session": CodeSessionBusy,
}

var messageCodeRules = []struct {
	keyword string
	code    string
}{
	{"too many transactions", CodeExportTooManyRows},
	{"time range spans", CodeExportRangeTooWide},
	{"model not allowed", CodeModelNotAllowed},
	{"token quota", CodeQuotaExceeded},
	{"quota exceeded", CodeQuotaExceeded},
	{"quota", CodeQuotaExceeded},
	{"insufficient credit", CodeInsufficientCredits},
	{"credit", CodeInsufficientCredits},
	{"rate limit", CodeRateLimited},
	{"too many request", CodeRateLimited},
	{"enterprise permissions", CodeForbidden},
	{"insufficient permission", CodeForbidden},
	{"forbidden", CodeForbidden},
	{"not found", CodeNotFound},
	{"authentication required", CodeAuthRequired},
	{"unauthorized", CodeAuthRequired},
	{"invalid", CodeInvalidRequest},
	{"required", CodeInvalidRequest},
	{"unavailable", CodeServiceUnavailable},
	{"redis down", CodeServiceUnavailable},
	{"timeout", CodeServiceUnavailable},
	{"internal", CodeInternal},
}

func codeForMessage(msg string) string {
	if msg == "" {
		return ""
	}
	lower := strings.ToLower(msg)
	if code, ok := knownMessageCodes[lower]; ok {
		return code
	}
	for _, rule := range messageCodeRules {
		if strings.Contains(lower, rule.keyword) {
			return rule.code
		}
	}
	return CodeRequestFailed
}

func JSONWithCode(w http.ResponseWriter, status int, code string, params map[string]interface{}, msg string) {
	JSON(w, status, APIResponse{Success: false, Error: msg, Code: code, Params: params})
}

func JSONWithRetryable(w http.ResponseWriter, status int, code string,
	params map[string]interface{}, msg string, retryable bool) {
	JSON(w, status, APIResponse{
		Success:   false,
		Error:     msg,
		Code:      code,
		Params:    params,
		Retryable: BoolPtr(retryable),
	})
}
