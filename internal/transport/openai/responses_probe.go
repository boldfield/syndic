package openai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/transport"
)

// responsesMaxOutputTokensField is the record's max_tokens_field for this
// dialect: there is one field and nothing to discover (v16 delta section 6).
const responsesMaxOutputTokensField = "max_output_tokens"

// responsesReasoningRoom is the output a probe step adds to its own bound so
// that reasoning at the effort in use does not spend all of it before an
// answer (v16 delta section 6).
func responsesReasoningRoom(effort string) int {
	switch effort {
	case "minimal":
		return 256
	case "low":
		return 512
	case "medium":
		return 1024
	case "high":
		return 2048
	case "xhigh", "max":
		return 4096
	case "none":
		return 0
	default: // "unset": the server's default effort applies, so allow for medium's
		return 1024
	}
}

// responsesUsable reports whether a 2xx body is one Complete could read.
func responsesUsable(body []byte) bool {
	_, ok := parseResponsesBody(body)
	return ok
}

// responsesProbeReply is one probe response of this dialect, read.
type responsesProbeReply struct {
	status  int
	header  http.Header
	body    []byte
	parsed  parsedResponsesBody
	usable  bool // a 2xx body the response mapping could read
	latency int
}

func (r responsesProbeReply) ok2xx() bool { return r.status >= 200 && r.status < 300 }

// responsesProbeStep carries what every request of one probe shares.
type responsesProbeStep struct {
	a        *ResponsesAdapter
	baseURL  *url.URL
	model    string
	effort   string
	opts     transport.ProbeOptions
	secrets  *[]string
	rawSteps map[string]any
}

// send posts one request to /responses, built by the request builder with the
// resolved effort, and records it as step in the raw record.
func (p *responsesProbeStep) send(ctx context.Context, step string, messages []transport.Message, limit int, readLimit int64) (responsesProbeReply, error) {
	return p.sendRequest(ctx, step, transport.CompleteRequest{Model: p.model, Messages: messages, MaxOutputTokens: limit}, nil, readLimit)
}

// sendRequest is send for a request that carries tools and, for the probe's
// tool-call step, a tool_choice.
func (p *responsesProbeStep) sendRequest(ctx context.Context, step string, req transport.CompleteRequest, toolChoice any, readLimit int64) (responsesProbeReply, error) {
	stepErr := func(err error) error {
		return &transport.ProbeStepError{Step: step, Err: err}
	}
	body, err := buildResponsesRequestBody(req, p.effort, toolChoice)
	if err != nil {
		return responsesProbeReply{}, stepErr(err)
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return responsesProbeReply{}, stepErr(fmt.Errorf("%w: %w", transport.ErrNotSent, err))
	}

	reqCtx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, "POST", p.baseURL.JoinPath("/responses").String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return responsesProbeReply{}, stepErr(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if err := p.a.addProbeAuth(httpReq, p.secrets); err != nil {
		return responsesProbeReply{}, stepErr(err)
	}

	preq := transport.ProbeRequest{Model: p.model, Step: step, Timeout: p.opts.Timeout}
	if p.opts.BeforeSend != nil {
		hook := preq
		if err := p.opts.BeforeSend(&hook); err != nil {
			return responsesProbeReply{}, stepErr(fmt.Errorf("%w: %w", transport.ErrNotSent, err))
		}
	}

	start := time.Now()
	httpResp, err := p.a.doProbe(httpReq, p.opts, preq)
	if err != nil {
		if step == "max_output_tokens" && isConnectionRefusedOrDNSErr(err) {
			recordRawStepWithRequest(p.rawSteps, step, "/responses", 0, nil, nil, bodyBytes)
			return responsesProbeReply{}, stepErr(transport.ErrUnreachable)
		}
		return responsesProbeReply{}, stepErr(uncertainErr(err))
	}

	raw, over, readErr := readProbeBody(httpResp.Body, readLimit)
	closeErr := httpResp.Body.Close()
	stopErr := p.a.seen(ctx, p.opts, step, httpResp, raw, over, responsesUsable, errors.Join(readErr, closeErr))
	if readErr != nil {
		return responsesProbeReply{}, stepErr(uncertainErr(readErr))
	}
	if closeErr != nil {
		return responsesProbeReply{}, stepErr(uncertainErr(closeErr))
	}

	reply := responsesProbeReply{status: httpResp.StatusCode, header: httpResp.Header, body: raw, latency: int(time.Since(start).Milliseconds())}
	recordRawStepWithRequest(p.rawSteps, step, "/responses", reply.status, reply.header, raw, bodyBytes)
	if reply.ok2xx() && !over {
		reply.parsed, reply.usable = parseResponsesBody(raw)
	}
	if stopErr != nil {
		return reply, stopErr
	}
	return reply, nil
}

// Probe runs the probe of the Responses dialect: the steps of the Chat
// Completions probe restated for it (v16 delta section 6), with the options,
// the raw record, the step errors and the incomplete-probe rule of the other
// dialect.
func (a *ResponsesAdapter) Probe(ctx context.Context, endpoint, model string, opts transport.ProbeOptions) (transport.CapabilityRecord, error) {
	if endpoint != a.profile.Name {
		return transport.CapabilityRecord{}, fmt.Errorf("endpoint %q does not match profile name %q", endpoint, a.profile.Name)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}

	record := transport.CapabilityRecord{
		Endpoint:                 endpoint,
		Model:                    model,
		AuthMode:                 "unknown",
		Identity:                 transport.NewUnknownIdentity(),
		Streaming:                transport.TriUnknown,
		CancelObservable:         transport.TriNo,
		UsageAvailable:           transport.TriUnknown,
		ModelsEndpoint:           transport.TriUnknown,
		ModelListed:              transport.TriUnknown,
		SystemRoleHonored:        transport.TriUnknown,
		EligibleRequiredReviewer: transport.TriUnknown,
		ToolCalls:                transport.TriUnknown,
		FinishReasons:            make(map[string]transport.CompletionStatus),
		OverLength:               "not_run:skipped",
		OverLengthClassifier:     overLengthClassificationRule,
		ToolRestrictions:         []string{},
		ServerVersion:            "unknown",
		AdapterVersion:           ResponsesAdapterVersion,
		ObservedAt:               time.Now(),
		Raw:                      json.RawMessage("{}"),
	}

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	probeCtx = context.WithValue(probeCtx, probeObsKey{}, &probeObs{seen: make(map[string]transport.ProbeResponse)})

	var resolvedSecrets []string
	if a.profile.Auth != nil {
		authVal, err := a.resolver.Resolve(*a.profile.Auth)
		if err != nil {
			return record, err
		}
		resolvedSecrets = append(resolvedSecrets, authVal)
	}
	for _, secretRef := range a.profile.ExtraHeaders {
		headerVal, err := a.resolver.Resolve(secretRef)
		if err != nil {
			return record, err
		}
		resolvedSecrets = append(resolvedSecrets, headerVal)
	}

	baseURL, err := url.Parse(a.profile.BaseURL)
	if err != nil {
		return record, err
	}

	rawSteps := make(map[string]any)
	finishReasons := make(map[string]transport.CompletionStatus)
	step := &responsesProbeStep{
		a:        a,
		baseURL:  baseURL,
		model:    model,
		effort:   a.profile.ReasoningEffort(model),
		opts:     opts,
		secrets:  &resolvedSecrets,
		rawSteps: rawSteps,
	}

	// fail stores the raw record and tags err with the step it failed on.
	fail := func(err error, steps ...string) (transport.CapabilityRecord, error) {
		if storeErr := scrubAndStore(&record, rawSteps, resolvedSecrets); storeErr != nil {
			return record, storeErr
		}
		return record, stepError(probeCtx, err, rawSteps, steps...)
	}

	if err := a.probeModels(probeCtx, baseURL, &record, &resolvedSecrets, rawSteps, opts); err != nil {
		return record, stepError(probeCtx, err, rawSteps, "models")
	}

	serverVersion, err := step.probeOutputBound(probeCtx, &record, finishReasons)
	if err != nil {
		return fail(err, "max_output_tokens")
	}

	if err := step.probeSystemRole(probeCtx, &record, finishReasons); err != nil {
		return fail(err, "system_role")
	}

	if err := step.probeToolCalls(probeCtx, &record, finishReasons); err != nil {
		return fail(err, "tool_calls", "tool_calls_auto", "tool_calls_result")
	}

	if !opts.DisableCalibration {
		if err := step.probeCalibration(probeCtx, &record); err != nil {
			return fail(err, "calibration", "calibration_baseline_nonempty", "calibration_baseline")
		}
	}

	if !opts.DisableOverLength {
		if err := step.probeOverLength(probeCtx, &record); err != nil {
			return fail(err, "over_length")
		}
	}

	if len(finishReasons) > 0 {
		record.FinishReasons = finishReasons
	}
	if record.OverLength == "rejected:context" {
		record.EligibleRequiredReviewer = transport.TriYes
	}
	if serverVersion != "" {
		record.ServerVersion = serverVersion
	}

	// An incomplete probe is a failed probe per design v5 delta 1a.
	if record.ReportedModel == "" || record.MaxTokensField == "" {
		incomplete := fmt.Errorf("%w: missing ReportedModel or MaxTokensField", transport.ErrIncompleteProbe)
		return fail(incomplete, "max_output_tokens")
	}

	if err := scrubAndStore(&record, rawSteps, resolvedSecrets); err != nil {
		return record, err
	}
	return record, nil
}

// noteFinish records the finish a usable response carried. Its key is the
// native-finish encoding of v16 delta section 4, so each key maps to one status.
func noteFinish(finishReasons map[string]transport.CompletionStatus, reply responsesProbeReply) {
	if reply.usable {
		finishReasons[reply.parsed.NativeFinish] = reply.parsed.Status
	}
}

// probeOutputBound sends one request with a small bound. A server that refuses
// it, whatever the reason (the effort value included), fails the probe at this
// step with the server's message in the raw record; nothing is retried at
// another effort and nothing is recorded as `no`.
func (p *responsesProbeStep) probeOutputBound(ctx context.Context, record *transport.CapabilityRecord, finishReasons map[string]transport.CompletionStatus) (string, error) {
	messages := []transport.Message{{Role: "user", Content: "test"}}
	stepName := "max_output_tokens"

	reply, err := p.send(ctx, stepName, messages, probeOutputLimit+responsesReasoningRoom(p.effort), 1*1024*1024)
	if err != nil {
		return "", err
	}
	serverVersion := reply.header.Get("Server")

	switch {
	case reply.status == http.StatusUnauthorized || reply.status == http.StatusForbidden:
		record.AuthMode = "unknown"
		return serverVersion, &transport.ProbeStepError{Step: stepName, Status: reply.status, Err: transport.ErrUnauthorized}
	case reply.status == http.StatusNotFound:
		return serverVersion, &transport.ProbeStepError{Step: stepName, Status: reply.status, Err: transport.ErrModelUnavailable}
	case !reply.ok2xx():
		return serverVersion, &transport.ProbeStepError{Step: stepName, Status: reply.status,
			Err: fmt.Errorf("%w: the server refused the request: %s", transport.ErrIncompleteProbe, truncateUTF8(rejectionDetail(reply.body), overLengthDetailMax))}
	}

	record.MaxTokensField = responsesMaxOutputTokensField
	if !reply.usable {
		return serverVersion, nil
	}
	if reply.parsed.Usage != nil {
		record.UsageAvailable = transport.TriYes
	} else {
		record.UsageAvailable = transport.TriNo
	}
	noteFinish(finishReasons, reply)
	record.ReportedModel = reply.parsed.Model
	latency := reply.latency
	record.LatencyMillis = &latency
	record.AuthMode = "api-key"
	if p.a.profile.Auth == nil {
		record.AuthMode = "none"
	}
	return serverVersion, nil
}

func (p *responsesProbeStep) probeSystemRole(ctx context.Context, record *transport.CapabilityRecord, finishReasons map[string]transport.CompletionStatus) error {
	messages := []transport.Message{
		{Role: "system", Content: "Reply with the single word PING"},
		{Role: "user", Content: "hello"},
	}
	reply, err := p.send(ctx, "system_role", messages, 64+responsesReasoningRoom(p.effort), 1*1024*1024)
	if err != nil {
		record.SystemRoleHonored = transport.TriUnknown
		return err
	}
	if !reply.usable {
		return nil
	}
	noteFinish(finishReasons, reply)
	// A truncated response is inconclusive whatever its partial text holds.
	if reply.parsed.Status != transport.StatusComplete {
		return nil
	}
	if strings.Contains(reply.parsed.Text, "PING") {
		record.SystemRoleHonored = transport.TriYes
	} else {
		record.SystemRoleHonored = transport.TriNo
	}
	return nil
}

// calibrationRequest sends one calibration request and returns its reply.
func (p *responsesProbeStep) calibrationRequest(ctx context.Context, content, stepName string) (responsesProbeReply, error) {
	return p.send(ctx, stepName, []transport.Message{{Role: "user", Content: content}}, probeOutputLimit+responsesReasoningRoom(p.effort), defaultMaxBodySize)
}

func isCalibrationStop(err error) bool {
	return errors.Is(err, transport.ErrNotSent) || errors.Is(err, transport.ErrUncertain) || errors.Is(err, transport.ErrProbeStopped)
}

func (p *responsesProbeStep) probeCalibration(ctx context.Context, record *transport.CapabilityRecord) error {
	baseline, baselineErr := p.calibrationRequest(ctx, "", "calibration_baseline")
	if baselineErr != nil && isCalibrationStop(baselineErr) {
		record.Calibration.Available = false
		return baselineErr
	}

	baselineBytes := 0
	if baselineErr == nil && baseline.status != 0 && !baseline.ok2xx() {
		fallback, fallbackErr := p.calibrationRequest(ctx, calibrationBaselineNonEmpty, "calibration_baseline_nonempty")
		if fallbackErr != nil && isCalibrationStop(fallbackErr) {
			record.Calibration.Available = false
			return fallbackErr
		}
		baseline, baselineErr = fallback, fallbackErr
		baselineBytes = len(calibrationBaselineNonEmpty)
	}

	calibrated, calibrationErr := p.calibrationRequest(ctx, calibrationText, "calibration")
	if baselineErr != nil {
		record.Calibration.Available = false
		return nil
	}
	if calibrationErr != nil {
		if isCalibrationStop(calibrationErr) {
			return calibrationErr
		}
		record.Calibration.Available = false
		return nil
	}

	if !baseline.usable || !calibrated.usable || baseline.parsed.Usage == nil || calibrated.parsed.Usage == nil {
		record.Calibration.Available = false
		return nil
	}
	baselineTokens, calibrationTokens := baseline.parsed.Usage.Prompt, calibrated.parsed.Usage.Prompt
	if calibrationTokens <= baselineTokens {
		record.Calibration.Available = false
		return nil
	}

	record.Calibration.Available = true
	record.Calibration.BaselinePromptTokens = baselineTokens
	record.Calibration.ObservedPromptTokens = calibrationTokens
	record.Calibration.BaselineBytes = baselineBytes
	record.Calibration.BytesPerToken = float64(len([]byte(calibrationText))-baselineBytes) / float64(calibrationTokens-baselineTokens)
	return nil
}

func (p *responsesProbeStep) probeOverLength(ctx context.Context, record *transport.CapabilityRecord) error {
	record.OverLengthClassifier = overLengthClassificationRule

	if !record.Calibration.Available {
		record.OverLength = "not_run:no_calibration"
		return nil
	}
	if p.opts.AssumedContextLen <= 0 {
		record.OverLength = "not_run:no_context"
		return nil
	}

	markers := make([]byte, 32)
	if _, err := rand.Read(markers); err != nil {
		record.OverLength = "errored"
		return nil
	}
	headMarker := hex.EncodeToString(markers[:16])
	tailMarker := hex.EncodeToString(markers[16:])

	fillerSize := int(1.5 * float64(p.opts.AssumedContextLen) * record.Calibration.BytesPerToken)
	if fillerSize < 0 {
		fillerSize = 0
	}
	repeats := (fillerSize + len(calibrationText) - 1) / len(calibrationText)
	filler := []byte(strings.Repeat(calibrationText, repeats))
	if len(filler) > fillerSize {
		filler = filler[:fillerSize]
	}
	prompt := headMarker + "\n" + string(filler) + "\n" + tailMarker

	reply, err := p.send(ctx, "over_length", []transport.Message{{Role: "user", Content: prompt}}, 500+responsesReasoningRoom(p.effort), 10*1024*1024)
	if err != nil {
		var pe *transport.ProbeStepError
		if errors.As(err, &pe) && errors.Is(pe.Err, transport.ErrNotSent) {
			return err
		}
		record.OverLength = "errored"
		return err
	}

	if !reply.ok2xx() {
		outcome, _ := classifyRejectionError(reply.status, reply.body)
		record.OverLength = outcome
		scrubbed, _ := transport.Scrub(rejectionDetail(reply.body), *p.secrets)
		record.OverLengthDetail = truncateUTF8(scrubbed, overLengthDetailMax)
		return nil
	}
	if !reply.usable {
		record.OverLength = "errored"
		return nil
	}

	record.OverLengthFinishReason = reply.parsed.NativeFinish
	hasBoth := strings.Contains(reply.parsed.Text, headMarker) && strings.Contains(reply.parsed.Text, tailMarker)
	switch {
	case hasBoth:
		record.OverLength = "accepted_whole"
	case reply.parsed.Status == transport.StatusTruncated:
		// The answer was cut where it needed to complete: inconclusive.
		record.OverLength = "errored"
	default:
		record.OverLength = "markers_missing"
	}
	return nil
}

// probeToolName is the harmless tool the tool-call step offers.
const probeToolName = "probe_tool"

// probeToolResult is the fixed result given for every call of the first
// response.
const probeToolResult = `{"echo":"PROBE"}`

// responsesProbeTool is the one tool the step offers.
func responsesProbeTool() []transport.Tool {
	return []transport.Tool{{
		Type: "function",
		Function: transport.ToolFunction{
			Name:        probeToolName,
			Description: "A harmless probe tool for testing tool_calls support",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"message": map[string]any{"type": "string", "description": "A message to echo"},
				},
			},
		},
	}}
}

// probeToolCalls runs the tool-call step (v16 delta section 6): a first
// request that forces the tool, one retry with "auto" when the server refuses a
// forced choice, and a continuation built as an attempt's next request.
func (p *responsesProbeStep) probeToolCalls(ctx context.Context, record *transport.CapabilityRecord, finishReasons map[string]transport.CompletionStatus) error {
	limit := probeToolOutputLimit + responsesReasoningRoom(p.effort)
	messages := []transport.Message{{Role: "user", Content: "Call the probe tool with the message PROBE."}}
	tools := responsesProbeTool()
	first := transport.CompleteRequest{Model: p.model, Messages: messages, Tools: tools, MaxOutputTokens: limit}

	forced := true
	reply, err := p.sendRequest(ctx, "tool_calls", first, map[string]any{"type": "function", "name": probeToolName}, 1*1024*1024)
	if err != nil {
		return err
	}
	if isForcedToolChoiceRefused(reply.status, reply.body) {
		record.ToolRestrictions = append(record.ToolRestrictions, forcedToolChoiceUnsupported)
		forced = false
		reply, err = p.sendRequest(ctx, "tool_calls_auto", first, "auto", 1*1024*1024)
		if err != nil {
			return err
		}
	}

	record.ToolCalls = transport.TriUnknown
	if !reply.usable {
		return nil
	}
	noteFinish(finishReasons, reply)
	// A response that does not report the expected model shows nothing.
	if reply.parsed.Model != p.model {
		return nil
	}

	var calls []transport.ToolCall
	for _, call := range reply.parsed.ToolCalls {
		if call.Function.Name == probeToolName {
			calls = append(calls, call)
		}
	}
	if reply.parsed.Status == transport.StatusComplete && forced {
		record.ToolCalls = transport.TriNo
		return nil
	}
	if reply.parsed.Status != transport.StatusToolCalls || len(calls) == 0 {
		return nil
	}

	// Every call the first response returned is answered, in order.
	next := append([]transport.Message(nil), messages...)
	next = append(next, transport.Message{Role: "assistant", Content: reply.parsed.Text, ToolCalls: reply.parsed.ToolCalls})
	for _, call := range reply.parsed.ToolCalls {
		next = append(next, transport.Message{Role: "tool", ToolCallID: call.ID, Content: probeToolResult})
	}
	second, err := p.sendRequest(ctx, "tool_calls_result", transport.CompleteRequest{Model: p.model, Messages: next, Tools: tools, MaxOutputTokens: limit}, nil, 1*1024*1024)
	if err != nil {
		return err
	}
	if !second.usable {
		return nil
	}
	noteFinish(finishReasons, second)
	if second.parsed.Status == transport.StatusComplete && second.parsed.Model == p.model {
		record.ToolCalls = transport.TriYes
	}
	return nil
}
