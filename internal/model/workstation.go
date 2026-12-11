package model

import "github.com/JulyZ0/chiron-desktop/internal/core"

type WorkstationType string

const (
	WorkstationDialogue  WorkstationType = "dialogue"
	WorkstationAgent     WorkstationType = "agent"
	WorkstationSkill     WorkstationType = "skill"
	WorkstationKnowledge WorkstationType = "knowledge"
	WorkstationPlugin    WorkstationType = "plugin"
)

func AllWorkstations() []WorkstationType {
	return []WorkstationType{
		WorkstationDialogue,
		WorkstationAgent,
		WorkstationSkill,
		WorkstationKnowledge,
		WorkstationPlugin,
	}
}

func IsValidWorkstation(s WorkstationType) bool {
	return core.IsKnownWorkstation(string(s))
}
