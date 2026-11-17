package apimanager

import "time"

type AccessSchedule struct {
	Enabled bool   `json:"enabled"`
	From    string `json:"from"`
	Until   string `json:"until"`
	Days    []int  `json:"days"`
	TZ      string `json:"tz"`
}

type Key struct {
	ID                   string
	Name                 string
	KeyPrefix            string
	ModelAccessMode      string
	AllowedModels        []string
	BlockedModels        []string
	AllowedCombos        []string
	CatalogScope         string
	AllowedEndpoints     []string
	Scopes               []string
	MaxRequestsPerMinute *int
	MaxRequestsPerDay    *int
	DailyUsageLimitUSD   *float64
	WeeklyUsageLimitUSD  *float64
	UsageLimitEnabled    bool
	MaxDevices           *int
	IPAllowlist          []string
	AccessSchedule       AccessSchedule
	ExpiresAt            *time.Time
	IsActive             bool
	RevokedAt            *time.Time
	IsBanned             bool
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type CreateInput struct {
	Name                 string
	ModelAccessMode      string
	AllowedModels        []string
	BlockedModels        []string
	AllowedCombos        []string
	CatalogScope         string
	AllowedEndpoints     []string
	Scopes               []string
	MaxRequestsPerMinute *int
	MaxRequestsPerDay    *int
	DailyUsageLimitUSD   *float64
	WeeklyUsageLimitUSD  *float64
	UsageLimitEnabled    bool
	MaxDevices           *int
	IPAllowlist          []string
	AccessSchedule       AccessSchedule
	ExpiresAt            *time.Time
}
