package capabilities

import _ "embed"

// embeddedManifest 是编译进二进制的能力清单。
//
// 内网部署可用 CHIRON_CAPABILITIES_MANIFEST 指向自己的清单替换整份内容。
//
//go:embed manifest.json
var embeddedManifest []byte
