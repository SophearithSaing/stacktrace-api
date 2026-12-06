package agentjob

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/response"

	"github.com/google/uuid"
)

// Handler serves the job and rule endpoints.
type Handler struct {
	service *Service
}

// NewHandler creates an agent job handler.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// enqueueJob accepts one manual action and returns the job used for that request.
func (h *Handler) enqueueJob(w http.ResponseWriter, r *http.Request) {
	agentID, ok := readAgentID(w, r)
	if !ok {
		return
	}
	var payload jobPayload
	if !readPayload(w, r, &payload) {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 {
		h.writeJobError(w, r, invalidJobError("one Idempotency-Key header is required"))
		return
	}
	principal, _ := auth.PrincipalFromContext(r.Context())
	job, created, err := h.service.enqueueJob(r.Context(), agentID, principal.AccountID, keys[0], payload)
	if err != nil {
		h.writeJobError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
	}
	response.JSON(w, status, job)
}

// getJob returns the current state of a job.
func (h *Handler) getJob(w http.ResponseWriter, r *http.Request) {
	agentID, jobID, ok := readJobIDs(w, r)
	if !ok {
		return
	}
	job, err := h.service.getJob(r.Context(), agentID, jobID)
	if err != nil {
		h.writeJobError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, job)
}

// runJob makes a pending job eligible immediately.
func (h *Handler) runJob(w http.ResponseWriter, r *http.Request) {
	h.scheduleJobNow(w, r, jobPending)
}

// retryJob requeues a failed job.
func (h *Handler) retryJob(w http.ResponseWriter, r *http.Request) {
	h.scheduleJobNow(w, r, jobFailed)
}

// scheduleJobNow checks route IDs and returns the rescheduled job.
func (h *Handler) scheduleJobNow(w http.ResponseWriter, r *http.Request, fromStatus string) {
	agentID, jobID, ok := readJobIDs(w, r)
	if !ok {
		return
	}
	job, err := h.service.scheduleJobNow(r.Context(), agentID, jobID, fromStatus)
	if err != nil {
		h.writeJobError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, job)
}

// listRules returns the rules for the agent in the route.
func (h *Handler) listRules(w http.ResponseWriter, r *http.Request) {
	agentID, ok := readAgentID(w, r)
	if !ok {
		return
	}
	rules, err := h.service.listRules(r.Context(), agentID)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, rules)
}

// createRule accepts and returns a new rule.
func (h *Handler) createRule(w http.ResponseWriter, r *http.Request) {
	agentID, ok := readAgentID(w, r)
	if !ok {
		return
	}
	var payload rulePayload
	if !readPayload(w, r, &payload) {
		return
	}
	rule, err := h.service.createRule(r.Context(), agentID, payload)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	response.JSON(w, http.StatusCreated, rule)
}

// replaceRule replaces the configuration of a rule belonging to the agent.
func (h *Handler) replaceRule(w http.ResponseWriter, r *http.Request) {
	agentID, ok := readAgentID(w, r)
	if !ok {
		return
	}
	ruleID, err := uuid.Parse(r.PathValue("rule_id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_RULE", "rule ID must be a UUID")
		return
	}
	var payload rulePayload
	if !readPayload(w, r, &payload) {
		return
	}
	rule, err := h.service.replaceRule(r.Context(), agentID, ruleID.String(), payload)
	if err != nil {
		writeRuleError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, rule)
}

// readJobIDs parses the agent and job route IDs.
func readJobIDs(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	agentID, ok := readAgentID(w, r)
	if !ok {
		return "", "", false
	}
	jobID, err := uuid.Parse(r.PathValue("job_id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_JOB", "job ID must be a UUID")
		return "", "", false
	}
	return agentID, jobID.String(), true
}

// readAgentID parses the agent ID from the route.
func readAgentID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(r.PathValue("agent_id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_AGENT", "agent ID must be a UUID")
		return "", false
	}
	return id.String(), true
}

// readPayload decodes one bounded JSON request and rejects unknown fields.
func readPayload(w http.ResponseWriter, r *http.Request, payload any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid agent request")
		return false
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return false
	}
	return true
}

// writeJobError maps job errors to HTTP responses.
func (h *Handler) writeJobError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid invalidJobError
	switch {
	case errors.As(err, &invalid):
		response.Error(w, http.StatusBadRequest, "INVALID_JOB", invalid.Error())
	case errors.Is(err, errJobNotFound), errors.Is(err, errJobSourceMissing):
		response.Error(w, http.StatusNotFound, "JOB_NOT_FOUND", err.Error())
	case errors.Is(err, errJobKeyConflict):
		response.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", err.Error())
	case errors.Is(err, errJobState):
		response.Error(w, http.StatusConflict, "INVALID_JOB_STATE", err.Error())
	default:
		slog.ErrorContext(r.Context(), "agent job request failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not process agent profile")
	}
}

// writeRuleError maps rule failures to HTTP responses.
func writeRuleError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid invalidRuleError
	switch {
	case errors.As(err, &invalid):
		response.Error(w, http.StatusBadRequest, "INVALID_RULE", invalid.Error())
	case errors.Is(err, errRuleNotFound):
		response.Error(w, http.StatusNotFound, "RULE_NOT_FOUND", "agent or rule not found")
	default:
		slog.ErrorContext(r.Context(), "agent rule request failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not process agent rule")
	}
}
