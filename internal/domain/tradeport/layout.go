package tradeport

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ArsvineZhu/MaaSilverPalace/internal/contract"
	"github.com/ArsvineZhu/MaaSilverPalace/internal/platform"
)

type WhitelistCategory struct {
	Tab      string              `json:"tab"`
	Keywords map[string][]string `json:"keywords"`
}

type Layout struct {
	SchemaVersion           int                            `json:"schema_version"`
	ROIs                    map[string][4]int              `json:"rois"`
	ClickPoints             map[string][2]int              `json:"click_points"`
	WhitelistCategories     map[string]WhitelistCategory   `json:"whitelist_categories"`
	DefaultMinSilverReserve int                            `json:"default_min_silver_reserve"`
	OCRKeywords             map[string]map[string][]string `json:"ocr_keywords"`
}

// Keywords 按确定顺序合并指定词条键的全部语系关键词。
func (l Layout) Keywords(key string) []string {
	return platform.MergeLocaleTerms(l.OCRKeywords[key])
}

type RunParams struct {
	Items            []string `json:"items"`
	MinSilverReserve int      `json:"min_silver_reserve"`
	DryRun           bool     `json:"dry_run"`
}

func DefaultParams(lay Layout) RunParams {
	return RunParams{
		Items:            []string{"reactor_crystals", "keys"},
		MinSilverReserve: lay.DefaultMinSilverReserve,
		DryRun:           false,
	}
}

func LoadLayout(dataDir string) (Layout, error) {
	p := filepath.Join(dataDir, "tradeport", "layout.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "read tradeport layout.json", err)
	}
	var lay Layout
	if err := json.Unmarshal(raw, &lay); err != nil {
		return Layout{}, contract.WrapFault(contract.ErrResourceInvalid, "parse tradeport layout.json", err)
	}
	return lay, nil
}
