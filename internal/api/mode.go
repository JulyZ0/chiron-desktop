package api

import "strings"


const (
	ModeAsk  = "ask"
	ModeAuto = "auto"
	ModeYOLO = "yolo"
)

const DefaultToolsMode = ModeYOLO

var validModes = map[string]bool{ModeAsk: true, ModeAuto: true, ModeYOLO: true}

func normalizeToolsMode(raw string) string {
	if validModes[raw] {
		return raw
	}
	if strings.TrimSpace(raw) == "" {
		return DefaultToolsMode
	}
	return ModeAuto
}
