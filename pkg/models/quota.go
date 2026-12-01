package models

type QuotaSummary struct {
	Gemini5hRemaining     float64 `json:"gemini_5h_remaining"`
	GeminiWeeklyRemaining float64 `json:"gemini_weekly_remaining"`
	Gemini5hReset         *string `json:"gemini_5h_reset"`
	GeminiWeeklyReset     *string `json:"gemini_weekly_reset"`
}

func NewQuotaSummary() *QuotaSummary {
	return &QuotaSummary{
		Gemini5hRemaining:     1.0,
		GeminiWeeklyRemaining: 1.0,
	}
}
