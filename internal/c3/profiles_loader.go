package c3

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
)

// CharacterNames holds localized character display names and aliases.
type CharacterNames struct {
	ZHCN    string   `json:"zh_cn"`
	ENUS    string   `json:"en_us"`
	Aliases []string `json:"aliases"`
}

// CharacterMotion holds movement body-type metadata.
type CharacterMotion struct {
	BodyType   string  `json:"body_type"`
	SpeedScale float64 `json:"speed_scale"`
}

// CharacterCombat holds per-character combat metadata used across c3, combat, and hilbert.
type CharacterCombat struct {
	Role               string  `json:"role"`
	Element            string  `json:"element"`
	Rarity             int     `json:"rarity"`
	CarryPriority      int     `json:"carry_priority"`
	Archetype          string  `json:"archetype"`
	SkillPriority      string  `json:"skill_priority"`
	UltPriority        string  `json:"ult_priority"`
	UltMechanic        string  `json:"ult_mechanic"`
	UltStanceDurationS float64 `json:"ult_stance_duration_s"`
	UltFinisherDelayS  float64 `json:"ult_finisher_delay_s"`
	UltCooldownS       float64 `json:"ult_cooldown_s"`
	PreferOnFieldSec   float64 `json:"prefer_on_field_sec"`
	BuffIntervalS      float64 `json:"buff_interval_s"`
	SimplifiedFriendly bool    `json:"simplified_friendly"`
}

// CharacterGifting holds gifting metadata for residents.
type CharacterGifting struct {
	PreferredTags []string `json:"preferred_tags"`
	ResidentHint  bool     `json:"resident_hint"`
	Priority      int      `json:"priority"`
}

// CharacterProgression holds progression/material farming metadata.
type CharacterProgression struct {
	TrialCategory string   `json:"trial_category"`
	TrialStage    string   `json:"trial_stage"`
	MaterialTags  []string `json:"material_tags"`
}

// CharacterProfile is the unified per-character record loaded from data/characters/profiles.json.
type CharacterProfile struct {
	ID          string               `json:"id"`
	Names       CharacterNames       `json:"names"`
	Avatars     []string             `json:"avatars"`
	Motion      CharacterMotion      `json:"motion"`
	Combat      CharacterCombat      `json:"combat"`
	Gifting     CharacterGifting     `json:"gifting"`
	Progression CharacterProgression `json:"progression"`
}

type characterProfilesFile struct {
	Characters []CharacterProfile `json:"characters"`
}

// LoadCharacterProfiles is the single shared reader for data/characters/profiles.json
// reused by c3, domain/combat, and domain/hilbert.
func LoadCharacterProfiles(dataDir string) ([]CharacterProfile, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "characters", "profiles.json"))
	if err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "read characters/profiles.json", err)
	}
	var doc characterProfilesFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "parse characters/profiles.json", err)
	}
	return doc.Characters, nil
}

// FindCharacterProfile looks up a character by ID, English name, Chinese name, or alias.
func FindCharacterProfile(chars []CharacterProfile, idOrAlias string) (CharacterProfile, bool) {
	trimmed := strings.TrimSpace(idOrAlias)
	q := strings.ToLower(trimmed)
	if q == "" {
		return CharacterProfile{}, false
	}
	for _, ch := range chars {
		if strings.ToLower(ch.ID) == q || strings.ToLower(ch.Names.ENUS) == q || ch.Names.ZHCN == trimmed {
			return ch, true
		}
		for _, al := range ch.Names.Aliases {
			if strings.ToLower(al) == q || al == trimmed {
				return ch, true
			}
		}
	}
	return CharacterProfile{}, false
}
