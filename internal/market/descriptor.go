package market

const (
	SourceDeployment = "deployment"
	SourceCatalog    = "catalog"
)

const (
	ProvideTool    = "tool"
	ProvideRoute   = "route"
	ProvideSkill   = "skill"
	ProvideCommand = "command"
	ProvideMCP     = "mcp"
	ProvideUI      = "ui"
)

var KnownProvides = []string{
	ProvideTool,
	ProvideRoute,
	ProvideSkill,
	ProvideCommand,
	ProvideMCP,
	ProvideUI,
}

var ExecutableProvides = []string{ProvideTool, ProvideRoute}

var Sources = []string{SourceDeployment, SourceBuiltin, SourceCatalog}

type ExtensionIntegrity struct {
	SHA256    string `json:"sha256,omitempty"`
	Signature string `json:"signature,omitempty"`
	KeyID     string `json:"key_id,omitempty"`
}

type ExtensionRequires struct {
	Env      []string `json:"env,omitempty"`
	Model    bool     `json:"model,omitempty"`
	Approval bool     `json:"approval,omitempty"`
	FS       []string `json:"fs,omitempty"`
	Net      []string `json:"net,omitempty"`
	Shell    bool     `json:"shell,omitempty"`
}

type ExtensionDescriptor struct {
	ID         string             `json:"id"`
	Version    string             `json:"version"`
	Source     string             `json:"source"`
	Provides   []string           `json:"provides"`
	Entry      string             `json:"entry"`
	Integrity  ExtensionIntegrity `json:"integrity"`
	Requires   ExtensionRequires  `json:"requires"`
	Executable bool               `json:"executable"`
}

func DescriptorsFromItems(items []Item) []ExtensionDescriptor {
	out := make([]ExtensionDescriptor, 0, len(items))
	for _, it := range items {
		desc := ExtensionDescriptor{
			ID:       it.ID,
			Version:  it.Version,
			Source:   SourceCatalog,
			Provides: []string{},
			Integrity: ExtensionIntegrity{
				SHA256: it.SHA256,
			},
			Requires: ExtensionRequires{
				Env:      it.Requires.Env,
				Model:    it.Requires.Model,
				Approval: it.Requires.Approval,
				FS:       it.Requires.FS,
				Net:      it.Requires.Net,
				Shell:    it.Requires.Shell,
			},
			Executable: false,
		}
		if it.Signature != nil {
			desc.Integrity.Signature = it.Signature.Value
			desc.Integrity.KeyID = it.Signature.KeyID
		}
		out = append(out, desc)
	}
	return out
}
