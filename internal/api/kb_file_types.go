package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

var (
	kbSelfHostedSuffixes = []string{".pdf"}
	kbCloudSuffixes      = []string{".doc", ".docx", ".pdf", ".ppt", ".pptx"}
)

func kbAllowedSuffixes(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "selfhosted":
		return kbSelfHostedSuffixes
	case "cloud":
		return kbCloudSuffixes
	default:
		return kbUnionSuffixes()
	}
}

func kbUnionSuffixes() []string {
	seen := map[string]bool{}
	for _, ext := range kbSelfHostedSuffixes {
		seen[ext] = true
	}
	for _, ext := range kbCloudSuffixes {
		seen[ext] = true
	}
	out := make([]string, 0, len(seen))
	for ext := range seen {
		out = append(out, ext)
	}
	sort.Strings(out)
	return out
}

func kbSuffixAllowed(provider, name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return false
	}
	for _, allowed := range kbAllowedSuffixes(provider) {
		if ext == allowed {
			return true
		}
	}
	return false
}

func kbTypeRejection(provider, name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		ext = "无扩展名"
	}
	return fmt.Sprintf("知识库（%s）不支持 %s 类型的文档，当前支持：%s",
		kbProviderLabel(provider), ext, strings.Join(kbAllowedSuffixes(provider), " "))
}

func kbProviderLabel(provider string) string {
	if strings.TrimSpace(provider) == "" {
		return "未设置"
	}
	return provider
}

type kbUnsupportedTypeError struct{ msg string }

func (e kbUnsupportedTypeError) Error() string { return e.msg }

func kbProviderOf(ctx context.Context, kbID, tenantID string) (string, bool) {
	if strings.TrimSpace(kbID) == "" {
		return "", false
	}
	var provider string
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT provider FROM knowledge_bases WHERE id = $1 AND tenant_id = $2`,
		kbID, tenantID).Scan(&provider); err != nil {
		return "", false
	}
	return provider, true
}

func kbProviderOfRequest(r *http.Request, kbID, tenantID string) (string, bool) {
	return kbProviderOf(r.Context(), kbID, tenantID)
}
