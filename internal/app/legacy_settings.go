package app

// legacySettings preserves the original field order and JSON names for
// validating pre-SQLite configuration hashes during one-time migration.
type legacyPrize struct {
	Name   string `json:"name"`
	Amount Amount `json:"amount"`
	Weight int64  `json:"weight"`
}

type legacySettings struct {
	Enabled                    bool          `json:"enabled"`
	CheckinEnabled             bool          `json:"checkin_enabled"`
	DrawEnabled                bool          `json:"draw_enabled"`
	ExchangeEnabled            bool          `json:"exchange_enabled"`
	Notice                     string        `json:"notice"`
	Campaign                   string        `json:"campaign_id"`
	Threshold                  Amount        `json:"checkin_threshold"`
	FirstReward                Amount        `json:"first_reward"`
	RandomMin                  Amount        `json:"random_min"`
	RandomMax                  Amount        `json:"random_max"`
	Bonus7                     Amount        `json:"bonus7"`
	Bonus15                    Amount        `json:"bonus15"`
	Bonus30                    Amount        `json:"bonus30"`
	Step                       Amount        `json:"chance_step"`
	CapEnabled                 bool          `json:"draw_cap_enabled"`
	Cap                        int64         `json:"draw_cap"`
	ExchangeMin                Amount        `json:"exchange_min"`
	ExchangeMax                Amount        `json:"exchange_max"`
	ExchangeDailyLimit         Amount        `json:"exchange_daily_limit"`
	RefreshMinutes             int64         `json:"leaderboard_refresh_minutes"`
	Prizes                     []legacyPrize `json:"prizes"`
	Hash                       string        `json:"hash"`
	CheckinBalanceEnabled      bool          `json:"checkin_balance_enabled,omitempty"`
	CheckinSubscriptionEnabled bool          `json:"checkin_subscription_enabled,omitempty"`
	SubscriptionThreshold      Amount        `json:"checkin_subscription_threshold,omitempty"`
}
