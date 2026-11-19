package combo

import "time"

const (
	StrategyPriority      = "priority"
	StrategyRoundRobin    = "round-robin"
	StrategyWeighted      = "weighted"
	StrategyFailover      = "failover"
	StrategyFillFirst     = "fill-first"
	StrategyLeastUsed     = "least-used"
	StrategyCostOptimized = "cost-optimized"

	WarningNameShadowsModel = "COMBO_NAME_SHADOWS_MODEL"
)

type Member struct {
	Model      string `json:"model"`
	Weight     int    `json:"weight"`
	Credential string `json:"credential"`
	Priority   int    `json:"priority"`
}

type Options struct {
	StickyRoundRobinLimit int    `json:"sticky_round_robin_limit"`
	SkipCooldown          bool   `json:"skip_cooldown"`
	CostBasis             string `json:"cost_basis"`
}

type Combo struct {
	ID        string
	Name      string
	Strategy  string
	Enabled   bool
	Members   []Member
	Options   Options
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Resolved struct {
	Model      string
	Credential string
	ComboID    string
	ComboName  string
	Options    Options
}

type CreateInput struct {
	// ID is the model id clients request; empty derives a slug from Name.
	ID       string
	Name     string
	Strategy string
	Enabled  *bool
	Members  []Member
	Options  Options
}

type UpdateInput struct {
	Name     *string
	Strategy *string
	Enabled  *bool
	Members  *[]Member
	Options  *Options
}
