package market

import (
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
)

type Kind string

const (
	KindAgent     Kind = "agent"
	KindSkill     Kind = "skill"
	KindKnowledge Kind = "knowledge"
	KindMCP       Kind = "mcp"
)

var Kinds = []Kind{KindAgent, KindSkill, KindKnowledge, KindMCP}

const SourceBuiltin = "builtin"

func ParseKind(s string) (Kind, error) {
	for _, k := range Kinds {
		if string(k) == s {
			return k, nil
		}
	}
	return "", fmt.Errorf("unknown kind %q: must be one of %s", s, strings.Join(kindStrings(), ", "))
}

func kindStrings() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, string(k))
	}
	return out
}

type Requires struct {
	Env      []string `json:"env,omitempty"`
	Model    bool     `json:"model,omitempty"`
	Approval bool     `json:"approval,omitempty"`
	FS       []string `json:"fs,omitempty"`
	Net      []string `json:"net,omitempty"`
	Shell    bool     `json:"shell,omitempty"`
}

type Item struct {
	Kind        Kind            `json:"kind"`
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Version     string          `json:"version,omitempty"`
	Author      string          `json:"author,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Homepage    string          `json:"homepage,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Requires    Requires        `json:"requires,omitempty"`

	Source string `json:"source"`
	Signed bool   `json:"signed"`
	Stale  bool   `json:"stale,omitempty"`

	ManifestURL string     `json:"manifest_url,omitempty"`
	SHA256      string     `json:"sha256,omitempty"`
	Signature   *Signature `json:"signature,omitempty"`
	MinEngine   string     `json:"min_engine,omitempty"`
}

type itemDef struct {
	Kind        Kind            `json:"kind"`
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Version     string          `json:"version,omitempty"`
	Author      string          `json:"author,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Homepage    string          `json:"homepage,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Requires    Requires        `json:"requires,omitempty"`

	ManifestURL string     `json:"manifest_url,omitempty"`
	SHA256      string     `json:"sha256,omitempty"`
	Signature   *Signature `json:"signature,omitempty"`
	MinEngine   string     `json:"min_engine,omitempty"`
}

//go:embed catalog/*.json
var builtinFS embed.FS

var builtinFiles = map[Kind]string{
	KindAgent:     "catalog/agents.json",
	KindSkill:     "catalog/skills.json",
	KindKnowledge: "catalog/knowledge.json",
	KindMCP:       "catalog/mcp.json",
}

var builtinCache = loadBuiltin()

func loadBuiltin() []Item {
	out := make([]Item, 0, 16)
	for kind, name := range builtinFiles {
		data, err := builtinFS.ReadFile(name)
		if err != nil {
			slog.Warn("market: read builtin catalog failed", "file", name, "error", err)
			continue
		}
		var defs []itemDef
		if err := json.Unmarshal(data, &defs); err != nil {
			slog.Warn("market: parse builtin catalog failed", "file", name, "error", err)
			continue
		}
		for _, d := range defs {
			if msg := validateDef(kind, d); msg != "" {
				slog.Warn("market: skip invalid builtin item",
					"file", name, "id", d.ID, "reason", msg)
				continue
			}
			out = append(out, Item{
				Kind:        d.Kind,
				ID:          d.ID,
				Name:        d.Name,
				Description: d.Description,
				Version:     d.Version,
				Author:      d.Author,
				Tags:        d.Tags,
				Homepage:    d.Homepage,
				Payload:     d.Payload,
				Requires:    d.Requires,
				Source:      SourceBuiltin,
				Signed:      false,
			})
		}
	}
	sortItems(out)
	return out
}

func validateDef(fileKind Kind, d itemDef) string {
	if d.Kind != fileKind {
		return fmt.Sprintf("kind %q does not match catalog file (%s)", d.Kind, fileKind)
	}
	if strings.TrimSpace(d.ID) == "" {
		return "id is required"
	}
	if !strings.HasPrefix(d.ID, string(d.Kind)+":") {
		return fmt.Sprintf("id %q must be prefixed with %q", d.ID, string(d.Kind)+":")
	}
	if strings.TrimSpace(d.Name) == "" {
		return "name is required"
	}
	if len(d.Payload) == 0 || string(d.Payload) == "null" {
		return "payload is required"
	}
	var probe map[string]any
	if err := json.Unmarshal(d.Payload, &probe); err != nil {
		return "payload must be a JSON object"
	}
	return ""
}

func sortItems(items []Item) {
	rank := make(map[Kind]int, len(Kinds))
	for i, k := range Kinds {
		rank[k] = i
	}
	sort.SliceStable(items, func(i, j int) bool {
		if rank[items[i].Kind] != rank[items[j].Kind] {
			return rank[items[i].Kind] < rank[items[j].Kind]
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
}

func BuiltinItems() []Item {
	out := make([]Item, len(builtinCache))
	copy(out, builtinCache)
	return out
}

type Query struct {
	Kind   Kind
	Q      string
	Tag    string
	Source string
}

func Filter(items []Item, q Query) []Item {
	needle := strings.ToLower(strings.TrimSpace(q.Q))
	tag := strings.ToLower(strings.TrimSpace(q.Tag))
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if q.Kind != "" && it.Kind != q.Kind {
			continue
		}
		if q.Source != "" && it.Source != q.Source {
			continue
		}
		if tag != "" && !hasTag(it.Tags, tag) {
			continue
		}
		if needle != "" && !matchesText(it, needle) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.ToLower(t) == want {
			return true
		}
	}
	return false
}

func matchesText(it Item, needle string) bool {
	for _, field := range []string{it.ID, it.Name, it.Description} {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

func Find(items []Item, source, id string) (Item, bool) {
	for _, it := range items {
		if it.ID != id {
			continue
		}
		if source != "" && it.Source != source {
			continue
		}
		return it, true
	}
	return Item{}, false
}
