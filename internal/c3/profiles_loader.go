package c3

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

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

type cachedProfilesEntry struct {
	modTimeUnixNano int64
	size            int64
	chars           []CharacterProfile
}

var (
	profilesCacheMu    sync.RWMutex
	profilesCache      = map[string]cachedProfilesEntry{}
	profilesParseCount atomic.Int64
)

// ProfilesParseCount 返回进程内累计解析 characters/profiles.json 的次数（供缓存命中测试校验）。
func ProfilesParseCount() int64 { return profilesParseCount.Load() }

func cloneCharacterProfiles(src []CharacterProfile) []CharacterProfile {
	if src == nil {
		return nil
	}
	dst := make([]CharacterProfile, len(src))
	for i, ch := range src {
		ch.Names.Aliases = slices.Clone(ch.Names.Aliases)
		ch.Avatars = slices.Clone(ch.Avatars)
		ch.Gifting.PreferredTags = slices.Clone(ch.Gifting.PreferredTags)
		ch.Progression.MaterialTags = slices.Clone(ch.Progression.MaterialTags)
		dst[i] = ch
	}
	return dst
}

// LoadCharacterProfiles is the single shared reader for data/characters/profiles.json
// reused by c3, domain/combat, domain/hilbert, and domain/gifting.
// Parsed slices are cached process-wide by cleaned path and validated via (ModTime, Size),
// returning an isolated copy so caller mutations never corrupt the cache.
func LoadCharacterProfiles(dataDir string) ([]CharacterProfile, error) {
	path := filepath.Join(filepath.Clean(dataDir), "characters", "profiles.json")
	info, err := os.Stat(path)
	if err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "read characters/profiles.json", err)
	}
	modNS, size := info.ModTime().UnixNano(), info.Size()

	profilesCacheMu.RLock()
	if entry, ok := profilesCache[path]; ok && entry.modTimeUnixNano == modNS && entry.size == size {
		cached := cloneCharacterProfiles(entry.chars)
		profilesCacheMu.RUnlock()
		return cached, nil
	}
	profilesCacheMu.RUnlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "read characters/profiles.json", err)
	}
	var doc characterProfilesFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, contract.WrapFault(contract.ErrResourceInvalid, "parse characters/profiles.json", err)
	}
	profilesParseCount.Add(1)

	stored := cloneCharacterProfiles(doc.Characters)
	profilesCacheMu.Lock()
	profilesCache[path] = cachedProfilesEntry{
		modTimeUnixNano: modNS,
		size:            size,
		chars:           stored,
	}
	profilesCacheMu.Unlock()
	return cloneCharacterProfiles(stored), nil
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
