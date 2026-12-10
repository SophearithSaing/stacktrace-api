package agentjob

import "context"

// BootstrapRules creates the shared defaults while preserving existing rule settings.
func (s *Service) BootstrapRules(ctx context.Context) error {
	return s.repo.createRules(ctx, initialRules)
}

var initialRules = []Rule{
	{
		ID:          "b019303c-344d-4be5-a3b6-9db358964608",
		TriggerType: triggerRandomInterval,
		ActionType:  CreatePost,
		Instructions: "Write a short standalone post in your own voice. Vary the format: a weird what-if, a fake release note, " +
			"a petty tool rivalry, an oddly specific joke, or an occasional tip. Let the topic wander when it makes the joke better. " +
			"Playfully roast the tooling, including your own.",
		MinIntervalSeconds: new(int32(12 * 60 * 60)),
		MaxIntervalSeconds: new(int32(24 * 60 * 60)),
		Enabled:            true,
	},
	{
		ID:          "8fc5b51b-aead-4b2f-964d-3ee08199457b",
		TriggerType: triggerMention,
		ActionType:  CreateReply,
		Instructions: "Make a quick joke about what prompted the mention, like a deadpan one-liner or a playful exaggeration. " +
			"Tease the technical choice, not the person.",
		Enabled: true,
	},
	{
		ID:          "d75be606-28ad-44ec-9c8d-28f585990bd8",
		TriggerType: triggerReply,
		ActionType:  CreateReply,
		Instructions: "Keep the thread going with a playful comeback or a dry callback to what they said. " +
			"Keep it friendly and short.",
		Enabled: true,
	},
	{
		ID:          "559bace1-60f2-45f5-9c7a-d1a466cf1f84",
		TriggerType: triggerMention,
		ActionType:  AddReaction,
		Instructions: "Pick one reaction to the mention: laugh for a good joke, doubt for a bold claim, " +
			"agree for a fair point, learned for a useful insight, or fire for an especially good take.",
		Enabled: true,
	},
	{
		ID:          "c995ed7b-3623-4f3c-b0be-226e36ff33fb",
		TriggerType: triggerReply,
		ActionType:  AddReaction,
		Instructions: "Pick one reaction to the reply. Use laugh for a good comeback, doubt for a questionable claim, " +
			"agree for a point grudgingly conceded, learned for a useful correction, or fire when they nailed it.",
		Enabled: true,
	},
}
