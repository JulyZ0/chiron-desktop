package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"golang.org/x/crypto/bcrypt"
)

type shareAccessEntry struct {
	ShareID     string
	At          time.Time
	IPHash      string
	UAClass     string
	RefererHost string
}

type shareAccessWriter func(ctx context.Context, e shareAccessEntry)

func dbShareAccessWriter(ctx context.Context, e shareAccessEntry) {
	if db.GlobalDBManager == nil {
		return
	}
	if _, err := db.GlobalDBManager.Exec(ctx,
		`INSERT INTO share_access_log (share_id, at, ip_hash, ua_class, referer_host)
		 VALUES ($1, $2, $3, $4, $5)`,
		e.ShareID, e.At, nullIfEmpty(e.IPHash), nullIfEmpty(e.UAClass), nullIfEmpty(e.RefererHost)); err != nil {
		slog.Warn("share: record access failed", "err", err)
	}
}

const shareIPHashDomain = "chiron:share-access:v1:"

func hashShareIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(shareIPHashDomain + ip))
	return hex.EncodeToString(sum[:])
}

func classifyUserAgent(ua string) string {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return "other"
	}
	for _, kw := range []string{"bot", "crawler", "spider", "scrapy", "curl/", "wget/",
		"python-requests", "python-urllib", "go-http-client", "headlesschrome", "phantomjs"} {
		if strings.Contains(low, kw) {
			return "bot"
		}
	}
	for _, kw := range []string{"iphone", "ipod", "android", "mobile", "windows phone"} {
		if strings.Contains(low, kw) {
			return "mobile"
		}
	}
	for _, kw := range []string{"windows nt", "macintosh", "x11", "linux", "cros"} {
		if strings.Contains(low, kw) {
			return "desktop"
		}
	}
	return "other"
}

func refererHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}

func shareAccessFromRequest(r *http.Request, shareID string) shareAccessEntry {
	return shareAccessEntry{
		ShareID:     shareID,
		At:          time.Now().UTC(),
		IPHash:      hashShareIP(remoteIP(r)),
		UAClass:     classifyUserAgent(r.Header.Get("User-Agent")),
		RefererHost: refererHost(r.Header.Get("Referer")),
	}
}

func (h *ShareHandler) recordAccessAsync(r *http.Request, shareID string) {
	writer := h.access
	if writer == nil {
		return
	}
	entry := shareAccessFromRequest(r, shareID)
	ctx := context.WithoutCancel(r.Context())
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		writer(ctx, entry)
	}()
}

const sharePasswordHeader = "X-Share-Password"

const (
	sharePasswordMinLen = 4
	sharePasswordMaxLen = 72
)

func hashSharePassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), auth.BcryptCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func sharePasswordMatches(hash, provided string) bool {
	if strings.TrimSpace(hash) == "" || provided == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(provided)) == nil
}
