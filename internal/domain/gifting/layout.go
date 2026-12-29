package gifting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/c3"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/vision"
)

type HSVRange struct {
	HMin      int `json:"h_min"`
	HMax      int `json:"h_max"`
	SMin      int `json:"s_min"`
	VMin      int `json:"v_min"`
	MinPixels int `json:"min_pixels"`
}

type HSVWrapRange struct {
	HLowMax   int `json:"h_low_max"`
	HHighMin  int `json:"h_high_min"`
	SMin      int `json:"s_min"`
	VMin      int `json:"v_min"`
	MinPixels int `json:"min_pixels"`
}

type TopStripSpec struct {
	CY          int      `json:"cy"`
	Radius      int      `json:"radius"`
	HaloRadius  int      `json:"halo_radius"`
	CXList      []int    `json:"cx_list"`
	GoldHaloHSV HSVRange `json:"gold_halo_hsv"`
}

type GiftBarSpec struct {
	X0               int          `json:"x0"`
	DX               int          `json:"dx"`
	CY               int          `json:"cy"`
	MaxVisibleSlots  int          `json:"max_visible_slots"`
	EmptyStopStreak  int          `json:"empty_stop_streak"`
	EmptyHalfW       int          `json:"empty_half_w"`
	EmptyY0          int          `json:"empty_y0"`
	EmptyH           int          `json:"empty_h"`
	EmptyLumaMax     float64      `json:"empty_luma_max"`
	HeartDX          int          `json:"heart_dx"`
	HeartY0          int          `json:"heart_y0"`
	HeartW           int          `json:"heart_w"`
	HeartH           int          `json:"heart_h"`
	HeartHSV         HSVWrapRange `json:"heart_hsv"`
	RarityDX         int          `json:"rarity_dx"`
	RarityY0         int          `json:"rarity_y0"`
	RarityW          int          `json:"rarity_w"`
	RarityH          int          `json:"rarity_h"`
	GoldHSV          HSVRange     `json:"gold_hsv"`
	PurpleHSV        HSVRange     `json:"purple_hsv"`
	ActiveBarMaxVMin int          `json:"active_bar_max_v_min"`
	DimmedBarMaxVMax int          `json:"dimmed_bar_max_v_max"`
}

type Layout struct {
	SchemaVersion int               `json:"schema_version"`
	ROIs          map[string][4]int `json:"rois"`
	ClickPoints   map[string][2]int `json:"click_points"`
	TopStrip      TopStripSpec      `json:"top_strip"`
	GiftBar       GiftBarSpec       `json:"gift_bar"`
}

type CharacterRoster struct {
	Characters []c3.CharacterProfile
}

func (r CharacterRoster) ResolveName(raw string) (string, bool) {
	norm := strings.TrimSpace(raw)
	if norm == "" {
		return "", false
	}
	lower := strings.ToLower(norm)
	for _, ch := range r.Characters {
		if strings.ToLower(ch.ID) == lower {
			return ch.ID, true
		}
	}
	bestID := ""
	bestLen := 0
	for _, ch := range r.Characters {
		terms := make([]string, 0, len(ch.Names.Aliases)+2)
		if ch.Names.ZHCN != "" {
			terms = append(terms, ch.Names.ZHCN)
		}
		if ch.Names.ENUS != "" {
			terms = append(terms, ch.Names.ENUS)
		}
		terms = append(terms, ch.Names.Aliases...)
		if kw, ok := vision.ContainsAnyNormalized(norm, terms); ok && len(kw) > bestLen {
			bestID = ch.ID
			bestLen = len(kw)
		}
	}
	return bestID, bestID != ""
}

type RunParams struct {
	Count  int    `json:"count"`
	Tier   string `json:"tier"`   // "prefer_liked" | "low_only" | "high_only" | "any"
	Target string `json:"target"` // "any_liked" | character ID (e.g. "ashley", "cynthia_ii")
	DryRun bool   `json:"dry_run"`
}

func DefaultParams() RunParams {
	return RunParams{
		Count:  1,
		Tier:   "prefer_liked",
		Target: "any_liked",
		DryRun: false,
	}
}

func LoadLayout(dataDir string) (Layout, error) {
	p := filepath.Join(dataDir, "gifting", "layout.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "read gifting layout.json", err)
	}
	var lay Layout
	if err := json.Unmarshal(raw, &lay); err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "parse gifting layout.json", err)
	}
	if lay.GiftBar.MaxVisibleSlots <= 0 || lay.GiftBar.DX <= 0 {
		return Layout{}, contract.NewFault(contract.ErrResourceInvalid, "gifting layout missing gift_bar geometry")
	}
	return lay, nil
}

func LoadCharacterRoster(dataDir string) (CharacterRoster, error) {
	chars, err := c3.LoadCharacterProfiles(dataDir)
	if err != nil {
		return CharacterRoster{}, err
	}
	return CharacterRoster{Characters: chars}, nil
}
