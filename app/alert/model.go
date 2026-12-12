// Package alert holds the alert model.
package alert

import (
	"time"

	"alertengine/app/rule/condition"
)

// Alert is one firing of a rule on a symbol.
type Alert struct {
	ID     int64
	UserID string
	RuleID int64
	Symbol string
	// Seq numbers the firings of one rule on one symbol; together they are
	// unique, so a firing can never be stored twice.
	Seq         int64
	TriggeredAt time.Time
	DetectedAt  time.Time
	Values      condition.Values
}
