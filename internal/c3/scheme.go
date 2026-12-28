package c3

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// ComboStep defines a single cancellable declarative combat step.
type ComboStep struct {
	Action   string `json:"action"` // "attack" | "attack_hold" | "skill" | "ultimate" | "switch" | "dodge" | "parry" | "wait"
	HoldMs   int    `json:"hold_ms,omitempty"`
	Repeat   int    `json:"repeat,omitempty"`
	Slot     int    `json:"slot,omitempty"`
	TargetID string `json:"target_id,omitempty"`
	Comment  string `json:"comment,omitempty"`
}

// CharacterCombo defines declarative rotations for a specific character ID or role fallback.
type CharacterCombo struct {
	DisplayName        string      `json:"display_name,omitempty"`
	Role               string      `json:"role"`
	UltMechanic        UltMechanic `json:"ult_mechanic,omitempty"`
	UltStanceDurationS float64     `json:"ult_stance_duration_s,omitempty"`
	UltFinisherDelayS  float64     `json:"ult_finisher_delay_s,omitempty"`
	MinFieldS          float64     `json:"min_field_s,omitempty"`
	BuffIntervalS      float64     `json:"buff_interval_s,omitempty"`
	SimplifiedAssist   []ComboStep `json:"simplified_assist,omitempty"`
	ClassicRotation    []ComboStep `json:"classic_rotation,omitempty"`
}

// ComboScheme defines a full declarative team combat scheme JSON file.
type ComboScheme struct {
	SchemaVersion int                       `json:"schema_version"`
	ID            string                    `json:"id"`
	Name          string                    `json:"name"`
	DefaultMode   CombatMode                `json:"default_mode"`
	Team          []string                  `json:"team"`
	Characters    map[string]CharacterCombo `json:"characters"`
	RoleFallbacks map[string]CharacterCombo `json:"role_fallbacks"`
}

// LoadComboScheme parses a declarative team combo JSON file from disk.
func LoadComboScheme(path string) (*ComboScheme, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "read combo scheme "+path, err)
	}
	var s ComboScheme
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "parse combo scheme "+path, err)
	}
	if s.DefaultMode == "" {
		s.DefaultMode = CombatModeSimplifiedAssist
	}
	return &s, nil
}

// ResolveSteps returns the combo step sequence for (charID, role, mode),
// falling back cleanly to role_fallbacks if the character has no dedicated entry.
func (s *ComboScheme) ResolveSteps(charID, role string, mode CombatMode) []ComboStep {
	if s == nil {
		return nil
	}
	if mode == "" {
		mode = s.DefaultMode
	}
	pick := func(c CharacterCombo) []ComboStep {
		if mode == CombatModeClassicRotation && len(c.ClassicRotation) > 0 {
			return c.ClassicRotation
		}
		if len(c.SimplifiedAssist) > 0 {
			return c.SimplifiedAssist
		}
		return c.ClassicRotation
	}
	idKey := strings.ToLower(strings.TrimSpace(charID))
	if c, ok := s.Characters[idKey]; ok {
		if steps := pick(c); len(steps) > 0 {
			return steps
		}
	}
	roleKey := strings.ToLower(strings.TrimSpace(role))
	if c, ok := s.RoleFallbacks[roleKey]; ok {
		if steps := pick(c); len(steps) > 0 {
			return steps
		}
	}
	// Map legacy archetype aliases ("carry" -> "main_dps", "sustain" -> "healer").
	switch roleKey {
	case "carry":
		if c, ok := s.RoleFallbacks["main_dps"]; ok {
			return pick(c)
		}
	case "sustain":
		if c, ok := s.RoleFallbacks["healer"]; ok {
			return pick(c)
		}
	}
	return nil
}
