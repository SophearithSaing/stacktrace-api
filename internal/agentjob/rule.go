package agentjob

import (
	"math/rand/v2"
	"time"
)

// Rule describes one recurring or event-based agent action.
type Rule struct {
	ID                 string      `json:"id"`
	AgentID            string      `json:"agent_id"`
	TriggerType        TriggerType `json:"trigger_type"`
	ActionType         ActionType  `json:"action_type"`
	Instructions       string      `json:"instructions"`
	MinIntervalSeconds *int32      `json:"min_interval_seconds"`
	MaxIntervalSeconds *int32      `json:"max_interval_seconds"`
	NextRunAt          *time.Time  `json:"next_run_at"`
	Enabled            bool        `json:"enabled"`
}

type rulePayload struct {
	TriggerType        TriggerType `json:"trigger_type"`
	ActionType         ActionType  `json:"action_type"`
	Instructions       string      `json:"instructions"`
	MinIntervalSeconds *int32      `json:"min_interval_seconds"`
	MaxIntervalSeconds *int32      `json:"max_interval_seconds"`
	Enabled            *bool       `json:"enabled"`
}

type invalidRuleError string

// Error returns the rule validation message.
func (e invalidRuleError) Error() string {
	return string(e)
}

// validate checks the action and the fields required by its trigger.
func (p rulePayload) validate() error {
	if !validActionType(p.ActionType) {
		return invalidRuleError("invalid action_type")
	}
	if !validInstructions(p.Instructions) {
		return invalidRuleError("instructions must contain 1–10000 characters and cannot be blank")
	}
	if p.Enabled == nil {
		return invalidRuleError("enabled is required")
	}
	switch p.TriggerType {
	case triggerRandomInterval:
		if p.ActionType != CreatePost {
			return invalidRuleError("random interval rules can only create root posts")
		}
		if p.MinIntervalSeconds == nil || p.MaxIntervalSeconds == nil ||
			*p.MinIntervalSeconds < 1 || *p.MaxIntervalSeconds < *p.MinIntervalSeconds {
			return invalidRuleError("random interval rules require positive intervals with min <= max")
		}
	case triggerMention, triggerReply:
		if p.MinIntervalSeconds != nil || p.MaxIntervalSeconds != nil {
			return invalidRuleError("event rules cannot specify intervals")
		}
	default:
		return invalidRuleError("invalid trigger_type")
	}
	return nil
}

// initialDelay chooses the first delay for a validated schedule.
func (p rulePayload) initialDelay() *int64 {
	if p.TriggerType != triggerRandomInterval {
		return nil
	}
	delay := randomInterval(*p.MinIntervalSeconds, *p.MaxIntervalSeconds)
	return &delay
}

// randomInterval chooses an inclusive whole-second delay.
func randomInterval(minimum, maximum int32) int64 {
	return int64(minimum) + rand.Int64N(int64(maximum)-int64(minimum)+1)
}
