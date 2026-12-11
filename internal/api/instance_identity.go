package api

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

const instanceProtocolVersion = 1

type instanceIdentity struct {
	InstanceID string `json:"instance_id"`
	DataDirKey string `json:"data_dir_key"`
	Protocol   int    `json:"protocol"`
}

func instanceIdentityFromEnv() instanceIdentity {
	return instanceIdentity{
		InstanceID: strings.TrimSpace(os.Getenv("CHIRON_INSTANCE_ID")),
		DataDirKey: strings.TrimSpace(os.Getenv("CHIRON_DATA_DIR_KEY")),
		Protocol:   instanceProtocolFromEnv(),
	}
}

func instanceProtocolFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("CHIRON_INSTANCE_PROTOCOL"))
	if raw == "" {
		return instanceProtocolVersion
	}
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return instanceProtocolVersion
		}
		n = n*10 + int(ch-'0')
	}
	if n <= 0 {
		return instanceProtocolVersion
	}
	return n
}

// localDataDirKey 把本地数据目录路径映射成一个稳定的 16 位十六进制键。
//
// 三步：去空格 → 反斜杠统一成正斜杠并小写 → 取 sha256 前 8 字节。
//
// **当前状态：实现完整、未接线。** 用途是让同一个数据目录在
// 不同情景下得到同一个短键（避免把完整路径写进对外响应）。
//
//nolint:unused // 保留：数据目录指纹，见上方说明（待实例身份落库接线）
func localDataDirKey(dataDir string) string {
	cleaned := strings.TrimSpace(dataDir)
	if cleaned == "" {
		return ""
	}
	cleaned = strings.ToLower(strings.ReplaceAll(cleaned, "\\", "/"))
	sum := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(sum[:8])
}

func mergeInstanceIdentity(deps map[string]string) {
	ident := instanceIdentityFromEnv()
	if ident.InstanceID == "" {
		return
	}
	deps["instance_id"] = ident.InstanceID
	deps["protocol"] = itoa(ident.Protocol)
	if ident.DataDirKey != "" {
		deps["data_dir_key"] = ident.DataDirKey
	}
}
