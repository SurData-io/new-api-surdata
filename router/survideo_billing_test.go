package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSurVideoBillingTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}, &model.QuotaData{}))

	origDB := model.DB
	origLogDB := model.LOG_DB
	origBatch := common.BatchUpdateEnabled
	origRedis := common.RedisEnabled
	origLogConsume := common.LogConsumeEnabled
	origDataExport := common.DataExportEnabled
	origQuotaPerUnit := common.QuotaPerUnit
	origQuotaRemind := common.QuotaRemindEnabled

	model.DB = db
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	common.LogConsumeEnabled = true
	common.DataExportEnabled = false
	common.QuotaPerUnit = 500000
	common.QuotaRemindEnabled = false

	t.Cleanup(func() {
		model.DB = origDB
		model.LOG_DB = origLogDB
		common.BatchUpdateEnabled = origBatch
		common.RedisEnabled = origRedis
		common.LogConsumeEnabled = origLogConsume
		common.DataExportEnabled = origDataExport
		common.QuotaPerUnit = origQuotaPerUnit
		common.QuotaRemindEnabled = origQuotaRemind
	})
}

func TestSurVideoBillingCallbackIdempotentAndQuotaDeduction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupSurVideoBillingTestDB(t)

	// Seed pricing: MiniMax-H3 tiered expression u("seconds") * 0.02, group ratio 1.0
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.PluginBillingExprOption: `{"hailuo::MiniMax-H3":"u(\"seconds\") * 0.02"}`,
	}))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"baidu-h3":1.0}`))

	user := model.User{
		Id:       65,
		Username: "zizidonghua",
		Status:   common.UserStatusEnabled,
		Group:    "baidu-h3",
		Quota:    5000000,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{
		Id:             97,
		UserId:         65,
		Key:            "zzdhkey123",
		Name:           "ZiZiDongHua MiniMax H3",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    5000000,
		UnlimitedQuota: false,
		Group:          "baidu-h3",
	}
	require.NoError(t, model.DB.Create(&token).Error)
	channel := model.Channel{
		Id:     6,
		Name:   "SurVideo",
		Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, model.DB.Create(&channel).Error)

	upstream, _ := url.Parse("http://127.0.0.1:18247")
	engine := gin.New()
	h := newSurVideoBillingHandler(upstream, "gw-secret", 6)
	engine.POST(surVideoBillingCallbackPath, h.handleCallback)

	payload := surVideoBillingEvent{
		TaskID:        "cgt-testtask000000000000000001",
		Owner:         "65",
		TokenID:       97,
		Group:         "baidu-h3",
		Protocol:      "v8_video",
		ClientModel:   "MiniMax-H3-MAX",
		ResolvedModel: "MiniMax-H3",
		RequestPath:   "/v8/videos/generations",
		RequestID:     "req-abc",
		Duration:      5,
		Resolution:    "768p",
		CompletedAt:   1798030000,
	}
	raw, _ := json.Marshal(payload)

	// 1) Non-loopback remote addr must be rejected (403).
	reqRemote := httptest.NewRequest(http.MethodPost, surVideoBillingCallbackPath, bytes.NewReader(raw))
	reqRemote.RemoteAddr = "10.1.2.120:43210"
	reqRemote.Header.Set("Authorization", "Bearer gw-secret")
	recRemote := httptest.NewRecorder()
	engine.ServeHTTP(recRemote, reqRemote)
	require.Equal(t, http.StatusForbidden, recRemote.Code)

	// 2) Wrong key must be rejected (401).
	reqBadKey := httptest.NewRequest(http.MethodPost, surVideoBillingCallbackPath, bytes.NewReader(raw))
	reqBadKey.RemoteAddr = "127.0.0.1:43210"
	reqBadKey.Header.Set("Authorization", "Bearer wrong")
	recBadKey := httptest.NewRecorder()
	engine.ServeHTTP(recBadKey, reqBadKey)
	require.Equal(t, http.StatusUnauthorized, recBadKey.Code)

	// 3) Valid callback settles 5s * $0.02 * 500,000 = 50,000 quota.
	reqOK := httptest.NewRequest(http.MethodPost, surVideoBillingCallbackPath, bytes.NewReader(raw))
	reqOK.RemoteAddr = "127.0.0.1:43210"
	reqOK.Header.Set("Authorization", "Bearer gw-secret")
	recOK := httptest.NewRecorder()
	engine.ServeHTTP(recOK, reqOK)
	require.Equal(t, http.StatusOK, recOK.Code)

	var res map[string]any
	require.NoError(t, json.Unmarshal(recOK.Body.Bytes(), &res))
	require.Equal(t, false, res["already_billed"])
	require.Equal(t, float64(50000), res["quota"])

	// Verify user quota, token quota, channel used_quota, and consume log.
	var updatedUser model.User
	require.NoError(t, model.DB.First(&updatedUser, 65).Error)
	require.Equal(t, 4950000, updatedUser.Quota)
	require.Equal(t, 50000, updatedUser.UsedQuota)
	require.Equal(t, 1, updatedUser.RequestCount)

	var updatedToken model.Token
	require.NoError(t, model.DB.First(&updatedToken, 97).Error)
	require.Equal(t, 4950000, updatedToken.RemainQuota)
	require.Equal(t, 50000, updatedToken.UsedQuota)

	var updatedCh model.Channel
	require.NoError(t, model.DB.First(&updatedCh, 6).Error)
	require.Equal(t, int64(50000), updatedCh.UsedQuota)

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ?", 65).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, model.LogTypeConsume, logs[0].Type)
	require.Equal(t, "MiniMax-H3-MAX", logs[0].ModelName)
	require.Equal(t, 50000, logs[0].Quota)
	require.Equal(t, "survideo:cgt-testtask000000000000000001", logs[0].UpstreamRequestId)
	require.Equal(t, "req-abc", logs[0].RequestId)

	// 4) Duplicate callback is idempotent: no second deduction, no second log.
	reqDup := httptest.NewRequest(http.MethodPost, surVideoBillingCallbackPath, bytes.NewReader(raw))
	reqDup.RemoteAddr = "127.0.0.1:43211"
	reqDup.Header.Set("Authorization", "Bearer gw-secret")
	recDup := httptest.NewRecorder()
	engine.ServeHTTP(recDup, reqDup)
	require.Equal(t, http.StatusOK, recDup.Code)
	require.NoError(t, json.Unmarshal(recDup.Body.Bytes(), &res))
	require.Equal(t, true, res["already_billed"])

	require.NoError(t, model.DB.First(&updatedUser, 65).Error)
	require.Equal(t, 4950000, updatedUser.Quota)
	require.NoError(t, model.LOG_DB.Where("user_id = ?", 65).Find(&logs).Error)
	require.Len(t, logs, 1)
}

func TestSurVideoSubmitQuotaGuardAndBillingHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupSurVideoBillingTestDB(t)

	require.NoError(t, model.DB.Create(&model.User{Id: 70, Username: "empty", AffCode: "aff70", Status: common.UserStatusEnabled, Group: "baidu-h3", Quota: 0}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 71, Username: "funded", AffCode: "aff71", Status: common.UserStatusEnabled, Group: "baidu-h3", Quota: 100000}).Error)

	var seenHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"cgt-ok"}`))
	}))
	defer upstream.Close()
	upstreamURL, _ := url.Parse(upstream.URL)

	engine := gin.New()
	auth := func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "70" {
			c.Set("id", 70)
			c.Set("token_id", 101)
		} else {
			c.Set("id", 71)
			c.Set("token_id", 102)
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "baidu-h3")
		c.Next()
	}
	registerSurVideoRoutes(engine, upstreamURL, "gw-key", auth, func(c *gin.Context) bool { return true })
	gateway := httptest.NewServer(engine)
	defer gateway.Close()

	// User 70 (quota 0) is rejected with 403.
	req0, err := http.NewRequest(http.MethodPost, gateway.URL+surVideoV8Path, bytes.NewBufferString(`{"model":"MiniMax-H3-MAX","prompt":"hi"}`))
	require.NoError(t, err)
	req0.Header.Set("X-Test-User", "70")
	resp0, err := gateway.Client().Do(req0)
	require.NoError(t, err)
	defer resp0.Body.Close()
	require.Equal(t, http.StatusForbidden, resp0.StatusCode)

	// User 71 (quota > 0) succeeds and forwards billing headers.
	req1, err := http.NewRequest(http.MethodPost, gateway.URL+surVideoV8Path, bytes.NewBufferString(`{"model":"MiniMax-H3-MAX","prompt":"hi"}`))
	require.NoError(t, err)
	req1.Header.Set("X-Test-User", "71")
	resp1, err := gateway.Client().Do(req1)
	require.NoError(t, err)
	defer resp1.Body.Close()
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	require.Equal(t, "102", seenHeaders.Get(surVideoTokenIDHeader))
	require.Equal(t, "baidu-h3", seenHeaders.Get(surVideoGroupHeader))
	require.Equal(t, "v8_video", seenHeaders.Get(surVideoProtocolHeader))
	require.Equal(t, surVideoV8Path, seenHeaders.Get(surVideoRequestPathHeader))
}

func TestSurVideoReconcilerRespectsCutoffAndIdempotency(t *testing.T) {
	setupSurVideoBillingTestDB(t)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.PluginBillingExprOption: `{"hailuo::MiniMax-H3":"u(\"seconds\") * 0.02"}`,
	}))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"baidu-h3":1.0}`))
	require.NoError(t, model.DB.Create(&model.User{Id: 65, Username: "zizidonghua", Status: common.UserStatusEnabled, Group: "baidu-h3", Quota: 5000000}).Error)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/billing/succeeded", r.URL.Path)
		require.Equal(t, "Bearer gw-secret", r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []surVideoBillingEvent{
				{
					TaskID:        "cgt-oldtask0000000000000000001",
					Owner:         "65",
					Group:         "baidu-h3",
					ClientModel:   "MiniMax-H3-MAX",
					ResolvedModel: "MiniMax-H3",
					Duration:      5,
					Resolution:    "768p",
					CompletedAt:   1000,
				},
				{
					TaskID:        "cgt-newtask0000000000000000002",
					Owner:         "65",
					Group:         "baidu-h3",
					ClientModel:   "MiniMax-H3-MAX",
					ResolvedModel: "MiniMax-H3",
					Duration:      10,
					Resolution:    "768p",
					CompletedAt:   2000,
				},
			},
		})
	}))
	defer srv.Close()

	upstreamURL, _ := url.Parse(srv.URL)
	h := newSurVideoBillingHandler(upstreamURL, "gw-secret", 6)
	h.minCompletedAt = 1500
	h.client = srv.Client()

	h.reconcileOnce()
	h.reconcileOnce() // Second run must be idempotent.

	var user model.User
	require.NoError(t, model.DB.First(&user, 65).Error)
	// Only the 10s task (10 * 0.02 * 500,000 = 100,000) should be billed once.
	require.Equal(t, 4900000, user.Quota)

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ?", 65).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, "survideo:cgt-newtask0000000000000000002", logs[0].UpstreamRequestId)
}

func TestSurVideoModelPricePerSecondAndVideoRefSeconds(t *testing.T) {
	setupSurVideoBillingTestDB(t)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{
		"doubao-seedance-2-5-260628@480p": 0.03333,
		"doubao-seedance-2-5-260628@720p": 0.06666,
		"doubao-seedance-2-5-260628": 0.06666,
		"doubao-seedance-2-5-480p": 0.03333,
		"doubao-seedance-2-5-720p": 0.06666,
		"doubao-seedance-2-5-video-480p": 0.03333,
		"doubao-seedance-2-5-video-720p": 0.06666
	}`))

	// doubao-seedance-2-5-260628 billed dynamically by actual resolution: 480p -> 0.10 CNY/s, 720p -> 0.20 CNY/s
	qRaw480, _ := resolveSurVideoBillingQuota(surVideoBillingEvent{
		ClientModel:   "doubao-seedance-2-5-260628",
		ResolvedModel: "doubao-seedance-2-5-260628",
		Duration:      5,
		Resolution:    "480p",
	}, 0.411)
	require.Equal(t, 34247, qRaw480)

	qRaw720, _ := resolveSurVideoBillingQuota(surVideoBillingEvent{
		ClientModel:   "doubao-seedance-2-5-260628",
		ResolvedModel: "doubao-seedance-2-5-260628",
		Duration:      5,
		Resolution:    "720p",
	}, 0.411)
	require.Equal(t, 68493, qRaw720)

	// 480p 5s @ group_ratio 0.411 => 5 * 0.03333 * 0.411 * 500000 = 34247 (~0.50 CNY)
	q480, _ := resolveSurVideoBillingQuota(surVideoBillingEvent{
		ClientModel:   "doubao-seedance-2-5-480p",
		ResolvedModel: "doubao-seedance-2-5-260628",
		Duration:      5,
		Resolution:    "480p",
	}, 0.411)
	require.Equal(t, 34247, q480)

	// 720p 5s @ group_ratio 0.411 => 5 * 0.06666 * 0.411 * 500000 = 68493 (~1.00 CNY)
	q720, _ := resolveSurVideoBillingQuota(surVideoBillingEvent{
		ClientModel:   "doubao-seedance-2-5-720p",
		ResolvedModel: "doubao-seedance-2-5-260628",
		Duration:      5,
		Resolution:    "720p",
	}, 0.411)
	require.Equal(t, 68493, q720)

	// -video-480p: 5s output + 3s input_video_seconds = 8s => 8 * 0.03333 * 0.411 * 500000 = 54795 (~0.80 CNY)
	qVid480, _ := resolveSurVideoBillingQuota(surVideoBillingEvent{
		ClientModel:       "doubao-seedance-2-5-video-480p",
		ResolvedModel:     "doubao-seedance-2-5-260628",
		Duration:          5,
		InputVideoSeconds: 3,
		Resolution:        "480p",
	}, 0.411)
	require.Equal(t, 54795, qVid480)
}
