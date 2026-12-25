package router

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	surVideoTokenIDHeader       = "X-SurVideo-Token-Id"
	surVideoGroupHeader         = "X-SurVideo-Group"
	surVideoProtocolHeader      = "X-SurVideo-Protocol"
	surVideoRequestPathHeader   = "X-SurVideo-Request-Path"
	surVideoBillingCallbackPath = "/survideo-internal/billing-events"
)

type surVideoBillingEvent struct {
	TaskID            string  `json:"task_id"`
	Owner             string  `json:"owner"`
	TokenID           int     `json:"token_id,omitempty"`
	Group             string  `json:"group,omitempty"`
	Protocol          string  `json:"protocol,omitempty"`
	ClientModel       string  `json:"client_model,omitempty"`
	ResolvedModel     string  `json:"resolved_model"`
	RequestPath       string  `json:"request_path,omitempty"`
	RequestID         string  `json:"request_id,omitempty"`
	Duration          int     `json:"duration"`
	Resolution        string  `json:"resolution"`
	Ratio             string  `json:"ratio,omitempty"`
	InputImages       int     `json:"input_images,omitempty"`
	InputVideoSeconds float64 `json:"input_video_seconds,omitempty"`
	CompletedAt       int64   `json:"completed_at"`
}

type surVideoPriceMeta struct {
	BillingMode string
	ExprString  string
	MatchedTier string
	ModelPrice  float64
	ModelRatio  float64
	GroupRatio  float64
	UsageFacts  map[string]any
}

type surVideoBillingHandler struct {
	gatewayKey     string
	channelID      int
	upstream       *url.URL
	minCompletedAt int64
	client         *http.Client
	mu             sync.Mutex
}

func newSurVideoBillingHandler(upstream *url.URL, gatewayKey string, channelID int) *surVideoBillingHandler {
	var minCompletedAt int64
	if raw := strings.TrimSpace(os.Getenv("SURVIDEO_BILLING_SINCE")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			minCompletedAt = parsed
		}
	}
	return &surVideoBillingHandler{
		gatewayKey:     gatewayKey,
		channelID:      channelID,
		upstream:       upstream,
		minCompletedAt: minCompletedAt,
		client:         &http.Client{Timeout: 10 * time.Second},
	}
}

func registerSurVideoBilling(router *gin.Engine, upstream *url.URL, gatewayKey string, channelID int) *surVideoBillingHandler {
	if router == nil || upstream == nil || strings.TrimSpace(gatewayKey) == "" {
		return nil
	}
	h := newSurVideoBillingHandler(upstream, gatewayKey, channelID)
	router.POST(surVideoBillingCallbackPath, h.handleCallback)
	if common.IsMasterNode && model.DB != nil && model.LOG_DB != nil {
		go h.runReconciler()
	}
	return h
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	if addrPort, err := netip.ParseAddrPort(strings.TrimSpace(remoteAddr)); err == nil {
		return addrPort.Addr().IsLoopback()
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(remoteAddr)); err == nil {
		return addr.IsLoopback()
	}
	return false
}

func (h *surVideoBillingHandler) authorized(authHeader string) bool {
	expected := "Bearer " + h.gatewayKey
	return h.gatewayKey != "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(authHeader)), []byte(expected)) == 1
}

func (h *surVideoBillingHandler) handleCallback(c *gin.Context) {
	if !isLoopbackRemoteAddr(c.Request.RemoteAddr) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "loopback only"})
		return
	}
	if !h.authorized(c.GetHeader("Authorization")) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var ev surVideoBillingEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid billing event"})
		return
	}
	alreadyBilled, quota, err := h.settleEvent(ev)
	if err != nil {
		common.SysLog(common.LogText("survideo billing settle failed (task=%s, owner=%s): %s", ev.TaskID, ev.Owner, err.Error()))
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"already_billed": alreadyBilled,
		"quota":          quota,
	})
}

func resolveSurVideoGroupRatio(userGroup, usingGroup string) float64 {
	if usingGroup == "" {
		usingGroup = userGroup
	}
	if special, ok := ratio_setting.GetGroupGroupRatio(userGroup, usingGroup); ok {
		return special
	}
	return ratio_setting.GetGroupRatio(usingGroup)
}

func resolveSurVideoBillingQuota(ev surVideoBillingEvent, groupRatio float64) (int, surVideoPriceMeta) {
	seconds := ev.Duration
	if seconds <= 0 {
		seconds = 5
	}
	resolution := strings.ToUpper(strings.TrimSpace(ev.Resolution))
	facts := map[string]any{
		"seconds":             float64(seconds),
		"resolution":          resolution,
		"input_images":        float64(ev.InputImages),
		"input_video_seconds": ev.InputVideoSeconds,
	}
	meta := surVideoPriceMeta{
		GroupRatio: groupRatio,
		UsageFacts: facts,
	}

	clientModel := strings.TrimSpace(ev.ClientModel)
	resolvedModel := strings.TrimSpace(ev.ResolvedModel)
	primary := clientModel
	if primary == "" {
		primary = resolvedModel
	}

	// 1) Try NewAPI tiered task billing expression (same mechanism as Hailuo /v1/videos).
	exprStr, _, ok := billing_setting.ResolveTaskBillingExpr("hailuo", primary, resolvedModel)
	if !ok {
		exprStr, _, ok = billing_setting.ResolveTaskBillingExpr("", primary, resolvedModel)
	}
	if ok && strings.TrimSpace(exprStr) != "" && !billingexpr.UsesFixedPricing(exprStr) {
		if cost, trace, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: facts}); err == nil && cost >= 0 {
			quota, _ := common.QuotaRoundChecked(cost * common.QuotaPerUnit * groupRatio)
			if quota < 0 {
				quota = 0
			}
			meta.BillingMode = billing_setting.BillingModeTieredExpr
			meta.ExprString = exprStr
			meta.MatchedTier = trace.MatchedTier
			return quota, meta
		}
	}

	// 2) Fallback to ModelPrice (USD per billable second for SurVideo models).
	// Prefer exact clientModel@resolution -> clientModel -> resolvedModel@resolution -> resolvedModel
	// so models like doubao-seedance-2-5-260628 can bill by actual delivery resolution while
	// explicit -video / -480p / -720p client models keep their exact entries.
	resLower := strings.ToLower(strings.TrimSpace(ev.Resolution))
	candidates := make([]string, 0, 4)
	addCandidate := func(name string) {
		if name == "" {
			return
		}
		for _, existing := range candidates {
			if existing == name {
				return
			}
		}
		candidates = append(candidates, name)
	}
	if primary != "" {
		if resLower != "" {
			addCandidate(primary + "@" + resLower)
		}
		addCandidate(primary)
	}
	if resolvedModel != "" && resolvedModel != primary {
		if resLower != "" {
			addCandidate(resolvedModel + "@" + resLower)
		}
		addCandidate(resolvedModel)
	}
	isVideoRefModel := strings.Contains(strings.ToLower(primary), "-video")
	for _, candidate := range candidates {
		if modelPrice, found := ratio_setting.GetModelPrice(candidate, false); found {
			billableSeconds := float64(seconds)
			if (isVideoRefModel || strings.Contains(strings.ToLower(candidate), "-video")) && ev.InputVideoSeconds > 0 {
				billableSeconds += ev.InputVideoSeconds
			}
			quota, _ := common.QuotaRoundChecked(modelPrice * billableSeconds * common.QuotaPerUnit * groupRatio)
			if quota < 0 {
				quota = 0
			}
			meta.ModelPrice = modelPrice
			return quota, meta
		}
	}

	// 3) Fallback to configured ModelRatio if present.
	for _, candidate := range []string{primary, resolvedModel} {
		if candidate == "" {
			continue
		}
		if ratio_setting.HasConfiguredModelRatio(candidate) {
			if modelRatio, ok, _ := ratio_setting.GetModelRatio(candidate); ok {
				quota, _ := common.QuotaFromFloatChecked(modelRatio / 2 * common.QuotaPerUnit * groupRatio)
				if quota < 0 {
					quota = 0
				}
				meta.ModelRatio = modelRatio
				return quota, meta
			}
		}
	}

	return 0, meta
}

func (h *surVideoBillingHandler) settleEvent(ev surVideoBillingEvent) (bool, int, error) {
	taskID := strings.TrimSpace(ev.TaskID)
	if taskID == "" {
		return false, 0, errors.New("missing task_id")
	}
	userID, err := strconv.Atoi(strings.TrimSpace(ev.Owner))
	if err != nil || userID <= 0 {
		return false, 0, errors.New("invalid owner user id")
	}
	if model.DB == nil || model.LOG_DB == nil {
		return false, 0, errors.New("database is not initialized")
	}

	upstreamKey := "survideo:" + taskID

	h.mu.Lock()
	defer h.mu.Unlock()

	exists, err := model.HasConsumeLogByUpstreamRequestId(userID, upstreamKey)
	if err != nil {
		return false, 0, err
	}
	if exists {
		return true, 0, nil
	}

	user, err := model.GetUserById(userID, false)
	if err != nil {
		return false, 0, err
	}
	usingGroup := strings.TrimSpace(ev.Group)
	if usingGroup == "" {
		usingGroup = user.Group
	}
	groupRatio := resolveSurVideoGroupRatio(user.Group, usingGroup)
	quota, priceMeta := resolveSurVideoBillingQuota(ev, groupRatio)

	displayModel := strings.TrimSpace(ev.ClientModel)
	if displayModel == "" {
		displayModel = strings.TrimSpace(ev.ResolvedModel)
	}
	actionName := strings.TrimSpace(ev.Protocol)
	if actionName == "" {
		actionName = "survideo"
	}

	other := model.NewLogOther()
	other.SetPublic("is_task", true)
	other.SetPublic("task_id", taskID)
	other.SetPublic("billing_source", "survideo")
	if ev.RequestPath != "" {
		other.SetPublic("request_path", ev.RequestPath)
	}
	other.SetPublic("model_price", priceMeta.ModelPrice)
	if priceMeta.ModelRatio > 0 {
		other.SetPublic("model_ratio", priceMeta.ModelRatio)
	}
	other.SetPublic("group_ratio", priceMeta.GroupRatio)
	if ev.ResolvedModel != "" && ev.ResolvedModel != displayModel {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", ev.ResolvedModel)
	}
	if priceMeta.BillingMode == billing_setting.BillingModeTieredExpr && priceMeta.ExprString != "" {
		other.SetPublic("billing_mode", billing_setting.BillingModeTieredExpr)
		other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(priceMeta.ExprString)))
		other.SetPublic("matched_tier", priceMeta.MatchedTier)
	}
	if len(priceMeta.UsageFacts) > 0 {
		other.SetPublic("usage_facts", priceMeta.UsageFacts)
	}

	paramsDesc := fmt.Sprintf("seconds: %d, resolution: %s, input_images: %d, input_video_seconds: %.2f",
		ev.Duration, strings.ToUpper(strings.TrimSpace(ev.Resolution)), ev.InputImages, ev.InputVideoSeconds)
	logContent := []*common.Message{
		common.NewMessage("Action {{action}}", map[string]any{"action": actionName}),
		common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": paramsDesc}),
	}

	balanceBefore, _ := model.GetUserQuota(userID, false)

	// Persist consume log first; its UpstreamRequestId acts as the durable idempotency marker.
	if err := model.RecordTaskBillingLogWithError(model.RecordTaskBillingLogParams{
		UserId:            userID,
		LogType:           model.LogTypeConsume,
		Content:           logContent,
		ChannelId:         h.channelID,
		ModelName:         displayModel,
		Quota:             quota,
		TokenId:           ev.TokenID,
		Group:             usingGroup,
		Other:             other,
		RequestId:         strings.TrimSpace(ev.RequestID),
		UpstreamRequestId: upstreamKey,
		CreatedAt:         ev.CompletedAt,
	}); err != nil {
		return false, 0, err
	}

	if quota > 0 {
		if err := model.DecreaseUserQuota(userID, quota, false); err != nil {
			common.SysLog(common.LogText("survideo billing failed to decrease user quota (user=%d, task=%s, quota=%d): %s", userID, taskID, quota, err.Error()))
		}
		if ev.TokenID > 0 {
			if token, tokErr := model.GetTokenById(ev.TokenID); tokErr == nil && token != nil {
				if err := model.DecreaseTokenQuota(ev.TokenID, token.Key, quota); err != nil {
					common.SysLog(common.LogText("survideo billing failed to decrease token quota (token=%d, task=%s, quota=%d): %s", ev.TokenID, taskID, quota, err.Error()))
				}
			}
		}
		model.UpdateUserUsedQuotaAndRequestCount(userID, quota)
		if h.channelID > 0 {
			model.UpdateChannelUsedQuota(h.channelID, quota)
		}
		service.CheckAndSendUserQuotaNotify(userID, user.Email, user.GetSetting(), balanceBefore, balanceBefore-quota)
	} else {
		model.UpdateUserUsedQuotaAndRequestCount(userID, 0)
	}

	return false, quota, nil
}

func (h *surVideoBillingHandler) reconcileOnce() {
	if h == nil || h.upstream == nil || h.gatewayKey == "" {
		return
	}
	since := time.Now().Add(-24 * time.Hour).Unix()
	if h.minCompletedAt > since {
		since = h.minCompletedAt
	}
	target := *h.upstream
	target.Path = "/internal/billing/succeeded"
	q := target.Query()
	q.Set("since", strconv.FormatInt(since, 10))
	q.Set("limit", "500")
	target.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+h.gatewayKey)
	resp, err := h.client.Do(req)
	if err != nil {
		common.SysLog(common.LogText("survideo billing reconciler fetch failed: %s", err.Error()))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		common.SysLog(common.LogText("survideo billing reconciler unexpected status: %d", resp.StatusCode))
		return
	}
	var payload struct {
		Items []surVideoBillingEvent `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		common.SysLog(common.LogText("survideo billing reconciler decode failed: %s", err.Error()))
		return
	}
	for _, ev := range payload.Items {
		if h.minCompletedAt > 0 && ev.CompletedAt > 0 && ev.CompletedAt < h.minCompletedAt {
			continue
		}
		if _, _, err := h.settleEvent(ev); err != nil {
			common.SysLog(common.LogText("survideo billing reconciler settle failed (task=%s): %s", ev.TaskID, err.Error()))
		}
	}
}

func (h *surVideoBillingHandler) runReconciler() {
	time.Sleep(15 * time.Second)
	h.reconcileOnce()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		h.reconcileOnce()
	}
}

func checkSurVideoSubmitQuota(c *gin.Context) bool {
	if model.DB == nil {
		return true
	}
	userID := c.GetInt("id")
	if userID <= 0 {
		return true
	}
	userQuota, err := model.GetUserQuota(userID, false)
	if err != nil {
		return true
	}
	if userQuota <= 0 {
		surVideoInsufficientQuota(c)
		return false
	}
	return true
}

func surVideoInsufficientQuota(c *gin.Context) {
	message := common.MessageWithRequestId("User quota is insufficient", c.GetString(common.RequestIdKey))
	code := "insufficient_user_quota"
	errType := "new_api_error"
	if strings.Contains(c.Request.URL.Path, surVideoTasks) {
		code = "QuotaExceeded"
		errType = "Forbidden"
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{
		"code":    code,
		"type":    errType,
		"message": message,
		"param":   "",
	}})
}

func surVideoProtocolFromPath(path string) string {
	switch {
	case isSurVideoV8Path(path):
		return "v8_video"
	case strings.Contains(path, surVideoTasks):
		return "ark_video"
	case strings.Contains(path, openAIVideoPath):
		return "openai_video"
	default:
		return "survideo"
	}
}

func attachSurVideoBillingHeaders(c *gin.Context, req *http.Request) {
	req.Header.Del(surVideoTokenIDHeader)
	req.Header.Del(surVideoGroupHeader)
	req.Header.Del(surVideoProtocolHeader)
	req.Header.Del(surVideoRequestPathHeader)
	if tokenID := c.GetInt("token_id"); tokenID > 0 {
		req.Header.Set(surVideoTokenIDHeader, strconv.Itoa(tokenID))
	}
	if group := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyUsingGroup)); group != "" {
		req.Header.Set(surVideoGroupHeader, group)
	}
	req.Header.Set(surVideoProtocolHeader, surVideoProtocolFromPath(c.Request.URL.Path))
	req.Header.Set(surVideoRequestPathHeader, c.Request.URL.Path)
}
