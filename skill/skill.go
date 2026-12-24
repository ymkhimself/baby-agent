package skill

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/ymkhimself/baby-agent/util"
)

type Skill struct {
	ID              string
	Name            string
	Description     string
	MainInstruction string
	Scripts         []string
	References      []string
}

type Manager struct {
	skillsDir string
	skills    []Skill
}

func (m *Manager) FormatForPrompt() string {
	return ""
}

func (m *Manager) LoadAll() error {
	if _, err := os.Stat(m.skillsDir); os.IsNotExist(err) {
		// Skills directory doesn't exist, that's ok
		return nil
	}
	entries, err := os.ReadDir(m.skillsDir)
	if err != nil {
		return fmt.Errorf("failed to read skills directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() { // 一个skill一个目录
			continue
		}
		skillID := entry.Name()
		skillData, err := LoadSkill(skillID)
		if err != nil {
			// One broken skill should not prevent the others from loading, but
			// the warning must be visible instead of disappearing into stdout.
			log.Printf("failed to load skill %s: %v", skillID, err)
			continue
		}
		m.skills = append(m.skills, skillData)
	}
	return nil
}

func NewManager() *Manager {
	skillsDir := filepath.Join(util.GetWorkspaceDir(), ".babyagent", "skills")
	return &Manager{
		skillsDir: skillsDir,
		skills:    []Skill{},
	}
}
