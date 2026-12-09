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
