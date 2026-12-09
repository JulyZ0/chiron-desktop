package model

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
	for _, w := range AllWorkstations() {
		if w == s {
			return true
		}
	}
	return false
}
