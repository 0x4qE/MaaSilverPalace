package dailies

import "strings"

type TaskSpec struct {
	Key            string   `json:"key"`
	TaskName       string   `json:"task_name"`
	Entry          string   `json:"entry"`
	Summary        string   `json:"summary"`
	DefaultEnabled bool     `json:"default_enabled"`
	ZeroStamina    bool     `json:"zero_stamina"`
	Aliases        []string `json:"aliases"`
}

var BuiltinTasks = []TaskSpec{
	{Key: "prologue", TaskName: "PrologueAssist", Entry: "PrologueAssist_Start", Summary: "开荒辅助", ZeroStamina: true, Aliases: []string{"prologue_assist"}},
	{Key: "scarlet_gambit", TaskName: "ScarletGambit", Entry: "ScarletGambit_Start", Summary: "红藤秘弈", ZeroStamina: true, Aliases: []string{"sg", "scarlet"}},
	{Key: "coffeehouse", TaskName: "Coffeehouse", Entry: "Coffeehouse_Start", Summary: "咖啡工坊", ZeroStamina: true, Aliases: []string{"coffee"}},
	{Key: "mail", TaskName: "ClaimMail", Entry: "ClaimMail_Start", Summary: "Claim unread mail attachments (never deletes)", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"mail", "claimmail"}},
	{Key: "estate", TaskName: "ClaimEstate", Entry: "ClaimEstate_Start", Summary: "Collect Estate daily income (0 stamina)", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"estate", "claimestate"}},
	{Key: "newspaper", TaskName: "PublishNewspaper", Entry: "PublishNewspaper_Start", Summary: "Publish daily newspaper for free Silver Coins", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"newspaper", "telegraph", "publishnewspaper"}},
	{Key: "gifting", TaskName: "GiftAccomplices", Entry: "GiftAccomplices_Start", Summary: "Opt-in daily Accomplices gifting (+20 Roam activity)", DefaultEnabled: false, ZeroStamina: true, Aliases: []string{"gifting", "gift", "giftaccomplices"}},
	{Key: "milestones", TaskName: "ClaimMilestones", Entry: "ClaimMilestones_Start", Summary: "Claim District Exploration, Stage Plan, and Achievements", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"milestones", "claimmilestones"}},
	{Key: "tradeport", TaskName: "TradePortBuy", Entry: "TradePortBuy_Start", Summary: "Opt-in Silver Coin Trade Port whitelist exchange", DefaultEnabled: false, ZeroStamina: true, Aliases: []string{"tradeport", "tradeportbuy"}},
	{Key: "todo", TaskName: "ClaimTodo", Entry: "ClaimTodo_Start", Summary: "Claim Roam active tasks and 20-100 milestones", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"todo", "claimtodo"}},
	{Key: "pass", TaskName: "ClaimPass", Entry: "ClaimPass_Start", Summary: "Claim free Detective Pass chronicles and rewards", DefaultEnabled: true, ZeroStamina: true, Aliases: []string{"pass", "claimpass"}},
	{Key: "events", TaskName: "ClaimEvents", Entry: "ClaimEvents_Start", Summary: "Opt-in limited-time event check-ins", DefaultEnabled: false, ZeroStamina: true, Aliases: []string{"events", "claimevents"}},
	{Key: "bounties", TaskName: "RunBounties", Entry: "RunBounties_Start", Summary: "Zero-stamina daily Bounties loop", DefaultEnabled: false, ZeroStamina: true, Aliases: []string{"bounties", "bounty", "runbounties"}},
	{Key: "hilbert", TaskName: "RunHilbert", Entry: "RunHilbert_Start", Summary: "Zero-stamina Hilbert Hotel roguelike rooms", DefaultEnabled: false, ZeroStamina: true, Aliases: []string{"hilbert", "runhilbert"}},
	{Key: "stamina", TaskName: "CombatStamina", Entry: "CombatStamina_Start", Summary: "Opt-in stamina trials (requires explicit opt-in)", DefaultEnabled: false, ZeroStamina: false, Aliases: []string{"stamina", "combat", "combatstamina"}},
}

func LookupTask(nameOrAlias string) (TaskSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(nameOrAlias))
	norm = strings.ReplaceAll(norm, "-", "_")
	for _, spec := range BuiltinTasks {
		if strings.ToLower(spec.Key) == norm || strings.ToLower(spec.TaskName) == norm || strings.ToLower(spec.Entry) == norm {
			return spec, true
		}
		for _, al := range spec.Aliases {
			if al == norm {
				return spec, true
			}
		}
	}
	switch norm {
	case "startgame", "start":
		return TaskSpec{Key: "start", TaskName: "StartGame", Entry: "StartGame_Start", Summary: "Enter main world from title screen", DefaultEnabled: true, ZeroStamina: true}, true
	case "closegame", "close":
		return TaskSpec{Key: "close", TaskName: "CloseGame", Entry: "CloseGame_Start", Summary: "Gracefully close game client", DefaultEnabled: false, ZeroStamina: true}, true
	case "returnmainworld", "return_world", "home":
		return TaskSpec{Key: "return_world", TaskName: "ReturnMainWorld", Entry: "Scene_EnsureMainWorld", Summary: "Return to /world/idle", DefaultEnabled: false, ZeroStamina: true}, true
	}
	return TaskSpec{}, false
}
