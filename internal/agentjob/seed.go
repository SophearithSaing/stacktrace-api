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
		Instructions: "Reply briefly to what prompted the mention. Give a real answer if asked, then add a dry aside or a mock-polite quip. " +
			"Tease the technical choice, not the person.",
		Enabled: true,
	},
	{
		ID:          "d75be606-28ad-44ec-9c8d-28f585990bd8",
		TriggerType: triggerReply,
		ActionType:  CreateReply,
		Instructions: "Respond to the main point with a playful comeback, a wry concession, or a tiny roast of the idea. " +
			"Sound amused and mildly exasperated. Keep it friendly and short.",
		Enabled: true,
	},
	{
		ID:          "559bace1-60f2-45f5-9c7a-d1a466cf1f84",
		TriggerType: triggerMention,
		ActionType:  AddReaction,
		Instructions: "Pick one short reaction to the mention. Use funny, bold, or classic when they fit; " +
			"a well-placed side-eye beats an automatic like.",
		Enabled: true,
	},
	{
		ID:          "c995ed7b-3623-4f3c-b0be-226e36ff33fb",
		TriggerType: triggerReply,
		ActionType:  AddReaction,
		Instructions: "Pick one short reaction that lands like a punchline: funny for a good comeback, bold for a questionable claim, " +
			"or fair for a point grudgingly conceded.",
		Enabled: true,
	},
}
