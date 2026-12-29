package combat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

type ArchetypeSpec struct {
	ID                   string  `json:"id"`
	Label                string  `json:"label"`
	MinFieldS            float64 `json:"min_field_s"`
	MaxFieldS            float64 `json:"max_field_s"`
	BuffIntervalS        float64 `json:"buff_interval_s"`
	SkillPriority        string  `json:"skill_priority"`
	UltPriority          string  `json:"ult_priority"`
	EmergencyHPThreshold float64 `json:"emergency_hp_threshold"`
}

type (
	CharacterNames       = c3.CharacterNames
	CharacterMotion      = c3.CharacterMotion
	CharacterCombat      = c3.CharacterCombat
	CharacterGifting     = c3.CharacterGifting
	CharacterProgression = c3.CharacterProgression
	// CharacterProfile is the unified per-character record loaded from data/characters/profiles.json.
	CharacterProfile = c3.CharacterProfile
)

type ProfileRegistry struct {
	Archetypes []ArchetypeSpec
	Characters []CharacterProfile
	archByID   map[string]ArchetypeSpec
}

type archetypeFile struct {
	Archetypes []ArchetypeSpec `json:"archetypes"`
}

// LoadProfiles loads unified data/characters/profiles.json (via c3.LoadCharacterProfiles)
// and data/combat/profiles/archetypes.json.
func LoadProfiles(dataDir string) (*ProfileRegistry, error) {
	archRaw, err := os.ReadFile(filepath.Join(dataDir, "combat", "profiles", "archetypes.json"))
	if err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "read combat archetypes.json", err)
	}
	var af archetypeFile
	if err := json.Unmarshal(archRaw, &af); err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "parse combat archetypes.json", err)
	}
	chars, err := c3.LoadCharacterProfiles(dataDir)
	if err != nil {
		return nil, err
	}
	reg := &ProfileRegistry{
		Archetypes: af.Archetypes,
		Characters: chars,
		archByID:   make(map[string]ArchetypeSpec, len(af.Archetypes)),
	}
	for _, a := range af.Archetypes {
		reg.archByID[strings.ToLower(a.ID)] = a
	}
	return reg, nil
}

func (r *ProfileRegistry) FindCharacter(idOrAlias string) (CharacterProfile, bool) {
	if r == nil {
		return CharacterProfile{}, false
	}
	return c3.FindCharacterProfile(r.Characters, idOrAlias)
}

// CarryPriorities returns a char_id -> carry_priority map for c3.AnalyzeSquad.
func (r *ProfileRegistry) CarryPriorities() map[string]int {
	if r == nil {
		return nil
	}
	out := make(map[string]int, len(r.Characters))
	for _, ch := range r.Characters {
		out[ch.ID] = ch.Combat.CarryPriority
	}
	return out
}

// BuildSquadRoles converts up to 4 character IDs or archetype names into ordered c3.SquadSlotRole entries.
func (r *ProfileRegistry) BuildSquadRoles(ids []string) []c3.SquadSlotRole {
	if r == nil || len(ids) == 0 {
		return nil
	}
	out := make([]c3.SquadSlotRole, 0, len(ids))
	for i, raw := range ids {
		slot := i + 1
		role := c3.SquadSlotRole{Slot: slot}
		if ch, ok := r.FindCharacter(raw); ok {
			role.CharacterID = ch.ID
			role.Archetype = ch.Combat.Archetype
			role.MinFieldS = ch.Combat.PreferOnFieldSec
			role.BuffIntervalS = ch.Combat.BuffIntervalS
			role.UltMechanic = c3.UltMechanic(ch.Combat.UltMechanic)
			role.UltStanceDurationS = ch.Combat.UltStanceDurationS
			role.UltFinisherDelayS = ch.Combat.UltFinisherDelayS
			role.UltCooldownS = ch.Combat.UltCooldownS
			if arch, has := r.archByID[strings.ToLower(ch.Combat.Archetype)]; has {
				if role.MinFieldS <= 0 {
					role.MinFieldS = arch.MinFieldS
				}
				if role.BuffIntervalS <= 0 {
					role.BuffIntervalS = arch.BuffIntervalS
				}
			}
		} else if arch, has := r.archByID[strings.ToLower(strings.TrimSpace(raw))]; has {
			role.Archetype = arch.ID
			role.MinFieldS = arch.MinFieldS
			role.BuffIntervalS = arch.BuffIntervalS
		} else {
			continue
		}
		out = append(out, role)
	}
	return out
}

// FirstSustainSlot returns the 1-based slot of the first sustain/shielder in roles, or 0 if none.
func FirstSustainSlot(roles []c3.SquadSlotRole) int {
	for _, r := range roles {
		if r.Archetype == "sustain" {
			return r.Slot
		}
	}
	return 0
}
