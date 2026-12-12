package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"encoding/pem"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"

	"golang.org/x/crypto/ssh"
)

const (
	gitPushTimeout = 120 * time.Second
	gitPushLockTTL = 10 * time.Minute
)

var (
	errGitDetachedHead  = errors.New("detached HEAD: checkout a branch before pushing")
	errGitRemoteMissing = errors.New("git remote not found")
	errGitRemoteInvalid = errors.New("git remote URL is not a supported https/ssh remote")
	errGitEmbeddedCreds = errors.New("git remote URL contains embedded credentials; remove them and use the credential manager")
)

type ProjectGitDeliveryHandler struct {
	*SessionMapHandler
	creds  *GitCredentialHandler
	python *engine.UpstreamClient
}

func NewProjectGitDeliveryHandler(creds *GitCredentialHandler, python *engine.UpstreamClient) *ProjectGitDeliveryHandler {
	return &ProjectGitDeliveryHandler{
		SessionMapHandler: NewSessionMapHandler(python),
		creds:             creds,
		python:            python,
	}
}

func (h *ProjectGitDeliveryHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/session-map/projects/{id}/git/remotes",
		authMW(rlMW(http.HandlerFunc(h.ListRemotes))))
	mux.Handle("POST /v1/session-map/projects/{id}/git/push",
		authMW(rlMW(http.HandlerFunc(h.Push))))
	h.RegisterPRRoutes(mux, authMW, rlMW)
}

type gitRemoteInfo struct {
	Name                string `json:"name"`
	URL                 string `json:"url"`
	Host                string `json:"host"`
	Scheme              string `json:"scheme"`
	EmbeddedCredentials bool   `json:"embedded_credentials"`
}

func (h *ProjectGitDeliveryHandler) ListRemotes(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	remotes, err := listGitRemotes(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list git remotes failed")
		return
	}
	OK(w, map[string]interface{}{"remotes": remotes})
}

func listGitRemotes(ctx context.Context, root string) ([]gitRemoteInfo, error) {
	out, err := gitRead(ctx, root, "remote")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(out)
	remotes := make([]gitRemoteInfo, 0, len(names))
	for _, name := range names {
		raw, err := gitRead(ctx, root, "remote", "get-url", "--push", name)
		if err != nil {
			continue
		}
		target, parseErr := parseGitRemoteURL(strings.TrimSpace(raw))
		info := gitRemoteInfo{Name: name, URL: sanitizeRemoteForDisplay(strings.TrimSpace(raw))}
		if parseErr != nil {
			remotes = append(remotes, info)
			continue
		}
		info.Host, info.Scheme = target.Host, target.Scheme
		info.EmbeddedCredentials = target.EmbeddedCredentials
		remotes = append(remotes, info)
	}
	return remotes, nil
}

type projectGitPushRequest struct {
	Remote       string `json:"remote"`
	CredentialID string `json:"credential_id"`
}

type projectGitPushResult struct {
	OK           bool   `json:"ok"`
	Remote       string `json:"remote"`
	Branch       string `json:"branch"`
	UpstreamSet  bool   `json:"upstream_set"`
	Summary      string `json:"summary"`
	CredentialID string `json:"credential_id"`
}

func (h *ProjectGitDeliveryHandler) Push(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if claims.APIKey {
		Forbidden(w, "git push requires interactive login")
		return
	}
	loc, release, ok := h.beginProjectGitWriteTTL(w, r, gitPushLockTTL)
	if !ok {
		return
	}
	defer release()

	var body projectGitPushRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	remote := strings.TrimSpace(body.Remote)
	if remote == "" {
		remote = "origin"
	}
	if !gitRemoteNameRe.MatchString(remote) {
		BadRequest(w, "invalid remote name")
		return
	}
	credID := strings.TrimSpace(body.CredentialID)
	if credID == "" {
		BadRequest(w, "credential_id is required")
		return
	}

	branch, err := currentGitBranch(r.Context(), loc.RootPath)
	if err != nil {
		if errors.Is(err, errGitDetachedHead) {
			JSONWithCode(w, http.StatusConflict, CodeGitDetachedHead, nil, err.Error())
			return
		}
		logAndRespond(w, err, http.StatusConflict, "read current branch failed")
		return
	}
	remoteURL, err := remotePushURL(r.Context(), loc.RootPath, remote)
	if err != nil {
		code := CodeGitRemoteMissing
		status := http.StatusConflict
		if errors.Is(err, errGitRemoteInvalid) || errors.Is(err, errGitEmbeddedCreds) {
			code = CodeGitRemoteInvalid
		}
		JSONWithCode(w, status, code, nil, err.Error())
		return
	}
	target, err := parseGitRemoteURL(remoteURL)
	if err != nil {
		JSONWithCode(w, http.StatusConflict, CodeGitRemoteInvalid, nil, err.Error())
		return
	}
	cred, secret, err := h.authorizePush(r.Context(), claims, loc.ID, credID, target)
	if err != nil {
		h.respondPushAuthErr(w, err)
		return
	}

	plan, err := buildPushPlan(r.Context(), loc.RootPath, remote, branch, target, cred, secret)
	if err != nil {
		logAndRespond(w, err, http.StatusConflict, "build push plan failed")
		return
	}
	defer plan.cleanup()

	stdout, stderr, runErr := gitRunTimeoutEnv(
		r.Context(), loc.RootPath, gitPushTimeout, plan.env, plan.args...,
	)
	if runErr != nil {
		reason := redactGitOutput(strings.TrimSpace(stderr), secret)
		if reason == "" {
			reason = redactGitOutput(strings.TrimSpace(stdout), secret)
		}
		if reason == "" {
			reason = "git push failed"
		}
		auditGitPush(r, claims, loc.ID, remote, branch, credID, target.Host, false, reason)
		JSONWithCode(w, http.StatusConflict, CodeGitPushFailed, nil, reason)
		return
	}
	summary := redactGitOutput(strings.TrimSpace(stdout), secret)
	if summary == "" {
		summary = fmt.Sprintf("%s -> %s/%s", branch, remote, branch)
	}
	h.touchCredential(r.Context(), cred.ID, claims)
	result := projectGitPushResult{
		OK: true, Remote: remote, Branch: branch, UpstreamSet: true,
		Summary: summary, CredentialID: credID,
	}
	auditGitPush(r, claims, loc.ID, remote, branch, credID, target.Host, true, "")
	OK(w, result)
}

func (h *ProjectGitDeliveryHandler) authorizePush(
	ctx context.Context, claims *auth.Claims, projectID, credID string, target gitRemoteTarget,
) (gitCredentialRow, gitCredentialSecret, error) {
	row, err := h.creds.loadRow(ctx, smTenantID(claims), claims.UserID, credID, true)
	if err != nil {
		return gitCredentialRow{}, gitCredentialSecret{}, err
	}
	if row.Status != "active" {
		return gitCredentialRow{}, gitCredentialSecret{}, fmt.Errorf("credential is disabled")
	}
	if len(row.ProjectIDs) > 0 && !containsString(row.ProjectIDs, projectID) {
		return gitCredentialRow{}, gitCredentialSecret{}, errGitCredentialProjectForbidden
	}
	if !sameGitHost(row.Host, target.Host, target.Scheme) {
		return gitCredentialRow{}, gitCredentialSecret{}, errGitCredentialHostMismatch
	}
	switch {
	case target.Scheme == "https" && row.Kind == gitCredentialKindSSHKey:
		return gitCredentialRow{}, gitCredentialSecret{}, errGitCredentialKindUnsupported
	case target.Scheme == "ssh" && row.Kind != gitCredentialKindSSHKey:
		return gitCredentialRow{}, gitCredentialSecret{}, errGitCredentialKindUnsupported
	}
	secret, err := h.creds.open(row.SecretCipher)
	if err != nil {
		return gitCredentialRow{}, gitCredentialSecret{}, err
	}
	return row, secret, nil
}

func (h *ProjectGitDeliveryHandler) respondPushAuthErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errGitCredentialNotFound):
		JSONWithCode(w, http.StatusNotFound, CodeGitCredentialNotFound, nil, "credential not found")
	case errors.Is(err, errGitCredentialProjectForbidden):
		JSONWithCode(w, http.StatusForbidden, CodeGitCredentialProjectForbidden, nil, "credential is not bound to this project")
	case errors.Is(err, errGitCredentialHostMismatch):
		JSONWithCode(w, http.StatusConflict, CodeGitCredentialHostMismatch, nil, "credential host does not match the remote")
	case errors.Is(err, errGitCredentialKindUnsupported):
		JSONWithCode(w, http.StatusBadRequest, CodeGitCredentialKindUnsupported, nil, "credential type does not match the remote protocol")
	default:
		logAndRespond(w, err, http.StatusInternalServerError, "authorize push failed")
	}
}

func (h *ProjectGitDeliveryHandler) touchCredential(ctx context.Context, credID string, claims *auth.Claims) {
	if claims == nil || credID == "" {
		return
	}
	_, _ = h.creds.store.Execute(ctx,
		`UPDATE user_git_credentials SET last_used_at=now()
		  WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
		credID, smTenantID(claims), claims.UserID)
}

type gitPushPlan struct {
	args    []string
	env     map[string]string
	cleanup func()
}

func buildPushPlan(
	ctx context.Context, root, remote, branch string, target gitRemoteTarget,
	cred gitCredentialRow, secret gitCredentialSecret,
) (gitPushPlan, error) {
	overrides, err := gitPushOverrides(ctx, root)
	if err != nil {
		return gitPushPlan{}, err
	}
	safeURL := target.SanitizedURL
	if target.Scheme == "ssh" && cred.Username != "" {
		safeURL = "ssh://" + url.User(cred.Username).String() + "@" + target.Host + "/" + target.Path
	}
	overrides = append(overrides,
		"-c", "remote."+remote+".url="+safeURL,
		"-c", "remote."+remote+".pushurl="+safeURL,
	)
	args := append(overrides, "push", "--porcelain", "--set-upstream", remote, branch)

	env := map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_SYSTEM":   os.DevNull,
	}
	cleanup := func() {}
	if target.Scheme == "https" {
		askpass, err := gitAskpassCommand()
		if err != nil {
			return gitPushPlan{}, err
		}
		env["GIT_ASKPASS"] = askpass
		env["CHIRON_GIT_ASKPASS"] = "1"
		env["CHIRON_GIT_USERNAME"] = cred.Username
		if cred.Kind == gitCredentialKindHTTPSToken {
			env["CHIRON_GIT_PASSWORD"] = secret.Token
		} else {
			env["CHIRON_GIT_PASSWORD"] = secret.Password
		}
		return gitPushPlan{args: args, env: env, cleanup: cleanup}, nil
	}

	tmpDir, err := os.MkdirTemp("", "chiron-push-")
	if err != nil {
		return gitPushPlan{}, err
	}
	cleanup = func() { _ = os.RemoveAll(tmpDir) }
	keyPath := filepath.Join(tmpDir, "id_key")
	keyBytes := []byte(secret.PrivateKey)
	if secret.Passphrase != "" {
		raw, err := ssh.ParseRawPrivateKeyWithPassphrase([]byte(secret.PrivateKey), []byte(secret.Passphrase))
		if err != nil {
			cleanup()
			return gitPushPlan{}, fmt.Errorf("decrypt SSH key: %w", err)
		}
		block, err := ssh.MarshalPrivateKey(raw, "")
		if err != nil {
			cleanup()
			return gitPushPlan{}, fmt.Errorf("re-encode SSH key: %w", err)
		}
		keyBytes = pemEncode(block)
	}
	if err := os.WriteFile(keyPath, keyBytes, 0o600); err != nil {
		cleanup()
		return gitPushPlan{}, err
	}
	knownHosts := filepath.Join(tmpDir, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(cred.SSHHostKey+"\n"), 0o600); err != nil {
		cleanup()
		return gitPushPlan{}, err
	}
	env["GIT_SSH_COMMAND"] = fmt.Sprintf(
		`ssh -i "%s" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile="%s" -o ConnectTimeout=15`,
		keyPath, knownHosts,
	)
	return gitPushPlan{args: args, env: env, cleanup: cleanup}, nil
}

func gitPushOverrides(ctx context.Context, root string) ([]string, error) {
	overrides, err := gitWriteOverrides(ctx, root)
	if err != nil {
		return nil, err
	}
	overrides = append(overrides,
		"-c", "credential.helper=",
		"-c", "core.askPass=",
		"-c", "core.sshCommand=",
		"-c", "http.sslVerify=true",
		"-c", "http.proxy=",
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
	)
	for _, key := range localGitConfigKeys(ctx, root, `^(credential|http|protocol)\.`) {
		overrides = append(overrides, "-c", key+"=")
	}
	for _, key := range []string{"core.sshCommand", "core.askPass"} {
		overrides = append(overrides, "-c", key+"=")
	}
	return overrides, nil
}

var configKeyRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var gitRemoteNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func localGitConfigKeys(ctx context.Context, root, pattern string) []string {
	out, err := gitRead(ctx, root, "config", "--local", "--get-regexp", pattern)
	if err != nil {
		return nil
	}
	keys := make([]string, 0, 8)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 || !configKeyRe.MatchString(fields[0]) {
			continue
		}
		keys = append(keys, fields[0])
	}
	return keys
}

var gitAskpassCommand = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return exe, nil
}

type gitRemoteTarget struct {
	Scheme              string
	Host                string
	Path                string
	SanitizedURL        string
	EmbeddedCredentials bool
}

func remotePushURL(ctx context.Context, root, remote string) (string, error) {
	names, err := gitRead(ctx, root, "remote")
	if err != nil {
		return "", err
	}
	found := false
	for _, name := range strings.Fields(names) {
		if name == remote {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("%w: %s", errGitRemoteMissing, remote)
	}
	out, err := gitRead(ctx, root, "remote", "get-url", "--push", remote)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func currentGitBranch(ctx context.Context, root string) (string, error) {
	out, err := gitRead(ctx, root, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return "", errGitDetachedHead
	}
	branch := strings.TrimSpace(out)
	if branch == "" || branch == "HEAD" {
		return "", errGitDetachedHead
	}
	if _, err := gitRead(ctx, root, "check-ref-format", "--branch", branch); err != nil {
		return "", fmt.Errorf("%w: invalid branch name", errGitDetachedHead)
	}
	return branch, nil
}

func parseGitRemoteURL(raw string) (gitRemoteTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return gitRemoteTarget{}, errGitRemoteInvalid
	}
	// git 会把以 `-` 开头的 URL 当成选项（如 --upload-pack=...）。远程地址
	// 由用户填写，这里先拒绝选项形状，避免把参数注入传给 git。
	if strings.HasPrefix(raw, "-") {
		return gitRemoteTarget{}, fmt.Errorf("%w: option-like remote", errGitRemoteInvalid)
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "ext::") ||
		strings.HasPrefix(lower, "git://") || strings.HasPrefix(lower, "http://") {
		return gitRemoteTarget{}, fmt.Errorf("%w: unsupported scheme", errGitRemoteInvalid)
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") ||
		(len(raw) >= 2 && raw[1] == ':') {
		return gitRemoteTarget{}, fmt.Errorf("%w: local path", errGitRemoteInvalid)
	}

	var scheme, host, repoPath, userinfo string
	switch {
	case strings.HasPrefix(lower, "https://"):
		scheme = "https"
		rest := raw[len("https://"):]
		at := strings.LastIndex(rest, "@")
		slash := strings.Index(rest, "/")
		if slash <= 0 {
			return gitRemoteTarget{}, errGitRemoteInvalid
		}
		authority := rest[:slash]
		repoPath = rest[slash+1:]
		if at >= 0 && at < slash {
			userinfo = authority[:at]
			authority = authority[at+1:]
		}
		host = authority
	case strings.HasPrefix(lower, "ssh://"):
		scheme = "ssh"
		rest := raw[len("ssh://"):]
		slash := strings.Index(rest, "/")
		if slash <= 0 {
			return gitRemoteTarget{}, errGitRemoteInvalid
		}
		authority := rest[:slash]
		repoPath = rest[slash+1:]
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			userinfo = authority[:at]
			authority = authority[at+1:]
		}
		host = authority
	default:
		colon := strings.Index(raw, ":")
		if colon <= 0 {
			return gitRemoteTarget{}, fmt.Errorf("%w: not an https/ssh remote", errGitRemoteInvalid)
		}
		scheme = "ssh"
		authority := raw[:colon]
		repoPath = raw[colon+1:]
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			userinfo = authority[:at]
			authority = authority[at+1:]
		}
		host = authority
	}
	if host == "" || repoPath == "" || strings.ContainsAny(host, "/\\") {
		return gitRemoteTarget{}, errGitRemoteInvalid
	}
	if strings.Contains(repoPath, "..") || strings.ContainsAny(repoPath, "?#") {
		return gitRemoteTarget{}, fmt.Errorf("%w: invalid repository path", errGitRemoteInvalid)
	}
	repoPath = strings.TrimPrefix(repoPath, "/")
	repoPath = strings.TrimSuffix(repoPath, "/")
	repoPath = strings.TrimSuffix(repoPath, ".git")
	if repoPath == "" {
		return gitRemoteTarget{}, errGitRemoteInvalid
	}
	embedded := false
	if userinfo != "" {
		if strings.Contains(userinfo, ":") {
			embedded = true
		}
	}
	if embedded {
		return gitRemoteTarget{}, errGitEmbeddedCreds
	}
	var sanitized string
	if scheme == "ssh" && strings.HasPrefix(lower, "ssh://") {
		sanitized = "ssh://" + host + "/" + repoPath
	} else if scheme == "ssh" {
		sanitized = "ssh://" + host + "/" + repoPath
	} else {
		sanitized = "https://" + host + "/" + repoPath
	}
	return gitRemoteTarget{
		Scheme: scheme, Host: host, Path: repoPath, SanitizedURL: sanitized,
	}, nil
}

func sanitizeRemoteForDisplay(raw string) string {
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		return raw[at+1:]
	}
	return raw
}

func sameGitHost(credHost, remoteHost, scheme string) bool {
	norm := func(host string) string {
		host = strings.ToLower(strings.TrimSpace(host))
		if h, port, err := net.SplitHostPort(host); err == nil {
			if (scheme == "https" && port == "443") || (scheme == "ssh" && port == "22") {
				return h
			}
			return net.JoinHostPort(h, port)
		}
		return host
	}
	return norm(credHost) == norm(remoteHost)
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func pemEncode(block *pem.Block) []byte {
	return pem.EncodeToMemory(block)
}

func redactGitOutput(raw string, secret gitCredentialSecret) string {
	if raw == "" {
		return ""
	}
	replacements := []string{
		secret.Token, "***",
		secret.Password, "***",
		secret.PrivateKey, "***",
		secret.Passphrase, "***",
	}
	out := strings.NewReplacer(replacements...).Replace(raw)
	out = regexp.MustCompile(`(?i)(gh[pousr]_[A-Za-z0-9]{16,}|glpat-[A-Za-z0-9_-]{16,})`).ReplaceAllString(out, "***")
	out = regexp.MustCompile(`(?i)(authorization:\s*)(\S+)`).ReplaceAllString(out, "$1***")
	out = regexp.MustCompile(`(?i)(https?://)([^/@\s]+)@`).ReplaceAllString(out, "$1***@")
	if len(out) > 4096 {
		out = out[len(out)-4096:]
	}
	return out
}

func auditGitPush(
	r *http.Request, claims *auth.Claims, projectID, remote, branch, credID, host string, ok bool, reason string,
) {
	if claims == nil {
		return
	}
	db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "project.git.push",
		"session_map_workspaces:"+projectID,
		"remote="+remote+" branch="+branch+" credential="+credID+" host="+host+" ok="+strconv.FormatBool(ok),
		remoteIP(r), map[string]interface{}{
			"project_id": projectID, "remote": remote, "branch": branch,
			"credential_id": credID, "host": host, "ok": ok, "reason": reason,
		})
}
