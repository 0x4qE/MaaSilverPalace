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
	Tabs                    map[string][2]int              `json:"tabs"`
	GridColsX               []int                          `json:"grid_cols_x"`
	GridRowsY               []int                          `json:"grid_rows_y"`
	CardHalfWH              [2]int                         `json:"card_half_wh"`
	CardClickDY             int                            `json:"card_click_dy"`
	ClickPoints             map[string][2]int              `json:"click_points"`
	WhitelistCategories     map[string]WhitelistCategory   `json:"whitelist_categories"`
	ItemAliases             [][]string                     `json:"item_aliases,omitempty"`
	DefaultMinSilverReserve int                            `json:"default_min_silver_reserve"`
	MaxBuysPerRun           int                            `json:"max_buys_per_run"`
	TimingsMS               map[string]int                 `json:"timings_ms"`
	OCRKeywords             map[string]map[string][]string `json:"ocr_keywords"`
}

// Keywords 按确定顺序合并指定词条键的全部语系关键词。
func (l Layout) Keywords(key string) []string {
	return platform.MergeLocaleTerms(l.OCRKeywords[key])
}

// TimingMS 读取指定动画稳定延时，缺失时回退到默认值。
func (l Layout) TimingMS(key string, fallback int) int {
	if v, ok := l.TimingsMS[key]; ok && v > 0 {
		return v
	}
	return fallback
}

type RunParams struct {
	BuyFirst           string   `json:"buy_first"`
	Blacklist          string   `json:"blacklist"`
	AllowCrystals      bool     `json:"allow_crystals"`
	AllowKeys          bool     `json:"allow_keys"`
	AllowElixirs       bool     `json:"allow_elixirs"`
	AllowExpBooks      bool     `json:"allow_exp_books"`
	AllowAscensionMats bool     `json:"allow_ascension_mats"`
	AllowGifts         bool     `json:"allow_gifts"`
	AllowScarletGambit bool     `json:"allow_scarlet_gambit"`
	AllowFurniture     bool     `json:"allow_furniture"`
	Items              []string `json:"items"`
	MinSilverReserve   int      `json:"min_silver_reserve"`
	MaxSpend           int      `json:"max_spend"`
	DryRun             bool     `json:"dry_run"`
}

func DefaultParams(lay Layout) RunParams {
	return RunParams{
		MinSilverReserve: lay.DefaultMinSilverReserve,
		MaxSpend:         0,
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
