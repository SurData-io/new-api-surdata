package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// CountClaudeTokens uses the selected vLLM channel's native tokenizer without
// invoking text generation or the relay's billing pipeline.
func CountClaudeTokens(c *gin.Context) {
	request, err := helper.GetAndValidateClaudeRequest(c)
	if err != nil {
		claudeTokenCountError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	info := relaycommon.GenRelayInfoClaude(c, request)
	info.InitChannelMeta(c)
	if info.ChannelType != constant.ChannelTypeVLLM {
		claudeTokenCountError(c, http.StatusNotImplemented, "api_error", "Token counting is unavailable for the selected channel.")
		return
	}
	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "The selected channel has an invalid model mapping.")
		return
	}

	var body map[string]json.RawMessage
	if err := common.UnmarshalBodyReusableNoCopy(c, &body); err != nil {
		claudeTokenCountError(c, http.StatusBadRequest, "invalid_request_error", "Invalid token-counting request.")
		return
	}
	body["model"], _ = json.Marshal(info.UpstreamModelName)
	payload, err := json.Marshal(body)
	if err != nil {
		claudeTokenCountError(c, http.StatusBadRequest, "invalid_request_error", "Invalid token-counting request.")
		return
	}

	client, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "Could not configure the upstream token-counting connection.")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	baseURL := strings.TrimSuffix(strings.TrimRight(info.ChannelBaseUrl, "/"), "/v1")
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+constant.ClaudeCountTokensPath, bytes.NewReader(payload))
	if err != nil || upstream.URL.Host == "" || (upstream.URL.Scheme != "https" && upstream.URL.Scheme != "http") {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "Invalid upstream token-counting URL.")
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Authorization", "Bearer "+info.ApiKey)
	for _, name := range []string{"Anthropic-Version", "Anthropic-Beta"} {
		if value := c.GetHeader(name); value != "" {
			upstream.Header.Set(name, value)
		}
	}
	if err := channel.ApplyHeaderOverride(info, c, upstream); err != nil {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "Invalid upstream token-counting header configuration.")
		return
	}
	// Counting is tied to this channel. Do not redirect the request or its credentials.
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := noRedirect.Do(upstream)
	if err != nil {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "The upstream token-counting request failed.")
		return
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		claudeTokenCountError(c, http.StatusBadRequest, "invalid_request_error", "The upstream rejected the token-counting payload.")
		return
	case http.StatusTooManyRequests:
		claudeTokenCountError(c, http.StatusTooManyRequests, "rate_limit_error", "The upstream token-counting rate limit was reached.")
		return
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		claudeTokenCountError(c, http.StatusNotImplemented, "api_error", "The selected vLLM endpoint does not expose native token counting.")
		return
	default:
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "The upstream token-counting request failed.")
		return
	}

	var result struct {
		InputTokens *int `json:"input_tokens"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil || result.InputTokens == nil || *result.InputTokens < 0 {
		claudeTokenCountError(c, http.StatusBadGateway, "api_error", "The upstream returned an invalid token count.")
		return
	}
	c.JSON(http.StatusOK, result)
}

func claudeTokenCountError(c *gin.Context, status int, errorType, message string) {
	c.JSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errorType,
			"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
		},
	})
}
