package anthropic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/baalimago/clai/internal/diag"
	"github.com/baalimago/clai/internal/models"
	"github.com/baalimago/clai/internal/runenv"
	"github.com/baalimago/clai/internal/text/generic"
	"github.com/baalimago/clai/pkg/claierr"
	pub_models "github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
)

const heuristicTokenCountFactor = 1.1

// stopReasonMaxTokens is the stop_reason of a reply cut at max_tokens.
const stopReasonMaxTokens = "max_tokens"

// decodeAnthropicError is anthropic's vendor decoder seat on the shared
// decode chain. The 429 branch above does not go through it — its facts live in
// response headers, not the body.
var decodeAnthropicError = decodeError

func (c *Claude) StreamCompletions(ctx context.Context, chat pub_models.Chat) (chan models.CompletionEvent, error) {
	req, err := c.constructRequest(ctx, chat)
	if err != nil {
		return nil, diag.Errorf("failed to construct request: %w", err)
	}
	c.amInputTokens, c.amCachedTokens, c.amOutputTokens = 0, 0, 0
	c.thinkingText, c.thinkingSignature, c.thinkingItems = "", "", nil
	// The stream reports its own usage; counting first would cost every
	// step an extra round trip, so it is only done when asked to print.
	if c.PrintInputCount {
		if _, err = c.CountInputTokens(ctx, chat); err != nil {
			return nil, diag.Errorf("failed to count input tokens: %w", err)
		}
	}
	return c.stream(ctx, req)
}

func (c *Claude) stream(ctx context.Context, req *http.Request) (chan models.CompletionEvent, error) {
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, claierr.NewTransport(err)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusTooManyRequests {
			retryAtStr := resp.Header.Get("anthropic-ratelimit-tokens-reset")
			resetAt, timeParseErr := time.Parse(time.RFC3339, retryAtStr)
			if timeParseErr != nil {
				runenv.Warnf(ctx, runenv.SubsystemVendorAnthropic, "failed to parse rate limit reset, defaulting to 30 seconds from now")
				resetAt = time.Now().Add(time.Minute / 2)
			}

			limitStr := resp.Header.Get("anthropic-ratelimit-input-tokens-limit")
			limit, atoiErr := strconv.Atoi(limitStr)
			if atoiErr != nil {
				runenv.Warnf(ctx, runenv.SubsystemVendorAnthropic, "failed to parse input tokens limit, defaulting to 0")
				limit = 0
			}

			remainingStr := resp.Header.Get("anthropic-ratelimit-tokens-remaining")
			remaining, atoiErr := strconv.Atoi(remainingStr)
			if atoiErr != nil {
				runenv.Warnf(ctx, runenv.SubsystemVendorAnthropic, "failed to parse am remaining tokens header: '%s', defaulting to 0", remainingStr)
				remaining = 0
			}

			// The header facts anthropic alone provides, built through the
			// claierr constructor directly (worklog 2026-09-05-error-propagation,
			// phase 5, D15).
			return nil, claierr.NewRateLimited(
				&claierr.APIError{StatusCode: resp.StatusCode, Body: string(body)},
				resetAt,
				remaining,
				limit,
			)
		}
		// Every other non-OK rides the shared decode chain: anthropic's own
		// decoder speaks first, the status baseline otherwise.
		return nil, generic.ResponseError(resp.StatusCode, body, decodeAnthropicError)
	}

	outChan, err := c.handleStreamResponse(ctx, resp)
	if err != nil {
		return nil, diag.Errorf("failed to parse response: %w", err)
	}
	return outChan, nil
}

func (c *Claude) handleStreamResponse(ctx context.Context, resp *http.Response) (chan models.CompletionEvent, error) {
	outChan := make(chan models.CompletionEvent)
	go func() {
		summary := generic.NewStreamSummary()
		c.summary = summary
		br := bufio.NewReader(summary.Body(resp.Body))
		record := func() {
			summary.Record(func(line string) { runenv.Debugf(ctx, runenv.SubsystemVendorAnthropic, "%s", line) })
		}
		defer func() {
			record()
			c.debugFullStreamMsg = ""
			resp.Body.Close()
			close(outChan)
		}()
		// Tool calls are held until the message ends: their output usage
		// arrives in the message_delta after the tool blocks.
		var pending []pub_models.Call
		emitPending := func() {
			for i, call := range pending {
				if i == 0 {
					call.ReasoningItems = c.thinkingItems
				}
				if !emitClaude(ctx, outChan, call) {
					return
				}
			}
		}
		// sawEvent is set by the first stream event; a body without one is
		// not a message stream.
		sawEvent := false
		for {
			token, err := br.ReadString('\n')
			if err != nil {
				if pending != nil {
					emitPending()
					return
				}
				if errors.Is(err, io.EOF) {
					// The Messages stream always ends with message_stop,
					// which returns above; reaching the end of the body
					// means no stream at all or one cut short.
					switch {
					case sawEvent:
						emitClaude(ctx, outChan, models.CompletionEvent(generic.TruncatedError("message_stop")))
					case token != "":
						c.handleFullResponse(ctx, token, outChan)
					default:
						emitClaude(ctx, outChan, models.CompletionEvent(generic.NoCompletionError(nil)))
					}
					// Terminal: a clean EOF must not emit a second, unconsumed error.
					// The consumer returns on io.EOF and never reads the channel
					// again; the follow-up send would block forever on the
					// abandoned channel (goroutine leak, fixed 2026-08-12).
					return
				}
				if !emitClaude(ctx, outChan, models.CompletionEvent(claierr.NewTransport(err))) {
					return
				}
				return
			}
			token = strings.TrimSpace(token)
			if ctx.Err() != nil {
				// On cancellation the session runner's <-ctx.Done() case (or the
				// channel close) ends the step normally; there is no need to emit an
				// error — and errors.New("context cancelled") would surface as a
				// terminal error because it does not satisfy context.Canceled
				// (worklog 2026-09-05-error-propagation, review 4, R4-02).
				return
			}
			if token == "" {
				continue
			}
			processed := c.handleToken(ctx, br, token)
			sawEvent = true
			if _, ended := processed.(error); ended {
				summary.Tokens(c.amInputTokens, c.amOutputTokens)
				record()
			}
			if call, isCall := processed.(pub_models.Call); isCall {
				pending = append(pending, call)
				continue
			}
			if pending != nil {
				if _, ended := processed.(error); ended {
					emitPending()
					return
				}
				continue
			}
			if cast, ok := processed.(string); ok && runenv.TraceEnabled(ctx, runenv.SubsystemVendorAnthropic) {
				c.debugFullStreamMsg += cast
				runenv.Tracef(ctx, runenv.SubsystemVendorAnthropic, "new bit: %v, full message: '%v'", cast, c.debugFullStreamMsg)
			}
			if !emitClaude(ctx, outChan, processed) {
				return
			}
			if _, isErr := processed.(error); isErr {
				// On any channel error the session runner ends the step and never
				// reads the channel again, so stop here exactly as for io.EOF/StopEvent —
				// otherwise the producer blocks on its next send and holds the response
				// body open until cancellation (worklog 2026-09-05-error-propagation,
				// review 4, R4-01).
				return
			}
		}
	}()
	return outChan, nil
}

// emitClaude sends evt to outChan unless the stream context was cancelled
// first, reporting whether the send succeeded. A consumer that returned on a
// terminal event or on ctx cancellation must not strand the producer on an
// unbuffered send.
func emitClaude(ctx context.Context, outChan chan models.CompletionEvent, evt models.CompletionEvent) bool {
	select {
	case outChan <- evt:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *Claude) handleFullResponse(ctx context.Context, token string, outChan chan models.CompletionEvent) {
	var rspBody ClaudeResponse
	err := json.Unmarshal([]byte(token), &rspBody)
	if err != nil {
		emitClaude(ctx, outChan, models.CompletionEvent(diag.Errorf("failed to unmarshal response: %w, resp body as string: %v", err, token)))
		return
	}
	produced := false
	for _, content := range rspBody.Content {
		switch content.Type {
		case "text":
			produced = produced || content.Text != ""
			emitClaude(ctx, outChan, content.Text)
		case "tool_use":
			produced = true
			emitClaude(ctx, outChan, pub_models.Call{
				Name:   content.Name,
				Inputs: content.Input,
			})
		}
	}
	if !produced {
		emitClaude(ctx, outChan, models.CompletionEvent(generic.NoCompletionError([]byte(token))))
	}
}

// streamErrorStatus is the HTTP status anthropic documents for each error
// type. An error event inside a 200 stream names only the type, so the
// status it would have had as a response decides its meaning.
var streamErrorStatus = map[string]int{
	"invalid_request_error": http.StatusBadRequest,
	"authentication_error":  http.StatusUnauthorized,
	"billing_error":         http.StatusPaymentRequired,
	"permission_error":      http.StatusForbidden,
	"not_found_error":       http.StatusNotFound,
	"request_too_large":     http.StatusRequestEntityTooLarge,
	"rate_limit_error":      http.StatusTooManyRequests,
	"api_error":             http.StatusInternalServerError,
	"timeout_error":         http.StatusGatewayTimeout,
	"overloaded_error":      529,
}

// streamError decodes the data of an error event like the body of a non-OK
// response. An error type without a documented status keeps the stream's
// own 200, which the chain reports as an unexpected provider response.
func streamError(data string) error {
	body := []byte(trimDataPrefix(strings.TrimSpace(data)))
	var envelope struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	status := http.StatusOK
	if err := json.Unmarshal(body, &envelope); err == nil {
		if documented, ok := streamErrorStatus[envelope.Error.Type]; ok {
			status = documented
		}
	}
	return generic.ResponseError(status, body, decodeAnthropicError)
}

func (c *Claude) handleToken(ctx context.Context, br *bufio.Reader, token string) models.CompletionEvent {
	tokSplit := strings.Split(token, " ")
	if len(tokSplit) != 2 {
		return fmt.Errorf("unexpected token length for token: '%v', expected format: 'event: <event>'", token)
	}
	eventTok := tokSplit[0]
	eventType := tokSplit[1]
	if eventTok != "event:" {
		return fmt.Errorf("unexpected token, want: 'event:', got: '%v'", eventTok)
	}
	eventType = strings.TrimSpace(eventType)
	c.summary.Event(eventType)
	switch eventType {
	case "message_stop":
		return io.EOF
	case "message_start":
		var start struct {
			Message struct {
				Usage TokenInfo `json:"usage"`
			} `json:"message"`
		}
		if err := readEventData(br, &start); err != nil {
			return diag.Errorf("message_start: %w", err)
		}
		c.recordStreamUsage(start.Message.Usage)
		return models.NoopEvent{}
	case "error":
		data, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return diag.Errorf("read error event: %w", err)
		}
		return streamError(data)
	case "message_delta":
		var delta struct {
			Delta struct {
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Usage *struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := readEventData(br, &delta); err != nil {
			return diag.Errorf("message_delta: %w", err)
		}
		if delta.Usage != nil {
			c.amOutputTokens = delta.Usage.OutputTokens
		}
		if delta.Delta.StopReason == stopReasonMaxTokens {
			runenv.Warnf(ctx, runenv.SubsystemVendorAnthropic, "the reply was cut off at the output token limit (stop_reason: %s)", delta.Delta.StopReason)
		}
		return models.NoopEvent{}

	case "content_block_start":
		c.debugFullStreamMsg = ""
		blockStart, err := br.ReadString('\n')
		if err != nil {
			return diag.Errorf("failed to read content_block_delta: %w", err)
		}
		return c.handleContentBlockStart(blockStart)
	// TODO: Print token amount
	case "content_block_delta":
		deltaToken, err := br.ReadString('\n')
		if err != nil {
			return diag.Errorf("failed to read content_block_delta: %w", err)
		}
		return c.handleContentBlockDelta(ctx, deltaToken)
	case "content_block_stop":
		blockStop, err := br.ReadString('\n')
		if err != nil {
			return diag.Errorf("failed to read content_block_stop: %w", err)
		}
		return c.handleContentBlockStop(blockStop)
	}

	// Jump down one line to setup next event
	br.ReadString('\n')
	return models.NoopEvent{}
}

func readEventData(br *bufio.Reader, dst any) error {
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return diag.Errorf("read event data: %w", err)
	}
	if err := json.Unmarshal([]byte(trimDataPrefix(strings.TrimSpace(line))), dst); err != nil {
		return diag.Errorf("decode event data: %w", err)
	}
	return nil
}

func trimDataPrefix(data string) string {
	return strings.TrimPrefix(data, "data: ")
}

func (c *Claude) stringFromDeltaToken(ctx context.Context, deltaToken string) (Delta, error) {
	deltaTokSplit := strings.Split(deltaToken, " ")
	if deltaTokSplit[0] != "data:" {
		return Delta{}, fmt.Errorf("unexpected split token. Expected: 'data:', got: '%v'", deltaTokSplit[0])
	}
	deltaJSONString := strings.Join(deltaTokSplit[1:], " ")
	var contentBlockDelta ContentBlockDelta
	err := json.Unmarshal([]byte(deltaJSONString), &contentBlockDelta)
	if err != nil {
		return Delta{}, diag.Errorf("failed to unmarshal deltaJsonString: '%v' to struct, err: %w", deltaJSONString, err)
	}
	if runenv.TraceEnabled(ctx, runenv.SubsystemVendorAnthropic) {
		runenv.Tracef(ctx, runenv.SubsystemVendorAnthropic, "delta struct: %+v\nstring: %v", debug.IndentedJsonFmt(contentBlockDelta), deltaJSONString)
	}
	return contentBlockDelta.Delta, nil
}

func (c *Claude) constructRequest(ctx context.Context, chat pub_models.Chat) (*http.Request, error) {
	// ignored for now as error is not used
	sysMsg, _ := chat.FirstSystemMessage()
	claudifiedMsgs, err := c.claudeMessages(chat)
	if err != nil {
		return nil, err
	}
	runenv.Debugf(ctx, runenv.SubsystemClaudifiedMsgs, "claudified messages: count=%d", len(claudifiedMsgs))
	if runenv.TraceEnabled(ctx, runenv.SubsystemClaudifiedMsgs) {
		runenv.Tracef(ctx, runenv.SubsystemClaudifiedMsgs, "claudified messages: %+v", debug.IndentedJsonFmt(claudifiedMsgs))
	}

	reqData := claudeReq{
		Model:         c.Model,
		Messages:      claudifiedMsgs,
		MaxTokens:     c.MaxTokens,
		Stream:        true,
		System:        sysMsg.Describe(),
		TopP:          c.TopP,
		TopK:          c.TopK,
		StopSequences: c.StopSequences,
		CacheControl:  ephemeralCache(),
	}
	if !c.omitsTemperature() {
		reqData.Temperature = c.Temperature
	}
	if len(c.tools) > 0 {
		reqData.Tools = c.tools
	}
	outCfg, err := c.outputConfig()
	if err != nil {
		return nil, err
	}
	reqData.OutputConfig = outCfg
	jsonData, err := json.Marshal(reqData)
	if err != nil {
		return nil, diag.Errorf("failed to marshal ClaudeReq: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, diag.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("anthropic-version", c.AnthropicVersion)
	runenv.Debugf(ctx, runenv.SubsystemVendorAnthropic, "request url=%s model=%s messages=%d tools=%d bytes=%d", c.URL, c.Model, len(claudifiedMsgs), len(c.tools), len(jsonData))
	if runenv.TraceEnabled(ctx, runenv.SubsystemVerbose) {
		runenv.Tracef(ctx, runenv.SubsystemVendorAnthropic, "Request: %+v", req)
	}
	return req, nil
}

func (c *Claude) CountInputTokens(ctx context.Context, chat pub_models.Chat) (int, error) {
	claudifiedMsgs, err := c.claudeMessages(chat)
	if err != nil {
		return 0, err
	}

	reqData := claudeReq{
		Model:    c.Model,
		Messages: claudifiedMsgs,
	}

	jsonData, err := json.Marshal(reqData)
	if err != nil {
		return 0, diag.Errorf("failed to marshal request: %w", err)
	}

	countURL := strings.TrimSuffix(c.URL, "/messages") + "/messages/count_tokens"
	if !strings.Contains(countURL, "anthropic.com") {
		// In tests or when using a custom URL, fall back to heuristic counting
		var count int
		for _, m := range chat.Messages {
			count += len(strings.Split(m.Describe(), " "))
		}
		heuristic := int(float64(count) * heuristicTokenCountFactor)
		c.amInputTokens = heuristic
		return heuristic, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, countURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return 0, diag.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("anthropic-version", c.AnthropicVersion)

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, claierr.NewTransport(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("token count request failed: %v, body: %v", resp.Status, string(body))
	}

	var tokenResp struct {
		InputTokens int `json:"input_tokens"`
	}

	if err := jsonv2.UnmarshalRead(resp.Body, &tokenResp); err != nil {
		return 0, diag.Errorf("failed to decode token count response: %w", err)
	}

	if c.PrintInputCount {
		runenv.Noticef(ctx, runenv.SubsystemVendorAnthropic, "Token count: %d", tokenResp.InputTokens)
	} else {
		runenv.Debugf(ctx, runenv.SubsystemVendorAnthropic, "Token count: %d", tokenResp.InputTokens)
	}

	c.amInputTokens = tokenResp.InputTokens
	return tokenResp.InputTokens, nil
}
