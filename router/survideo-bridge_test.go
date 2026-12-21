package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSurVideoBridgeKeepsProtocolAndAccountScope(t *testing.T) {
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "gateway-request-fixture")
		c.Next()
	})
	const id = "cgt-abcdefghijklmnopqrstuvwxyz"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "owner": r.Header.Get("X-SurVideo-Owner"),
			"auth": r.Header.Get("Authorization"), "body": string(body), "range": r.Header.Get("Range"),
			"requestID": r.Header.Get(surVideoRequestIDHeader), "submissionID": r.Header.Get(surVideoSubmissionIDHeader),
		})
	}))
	defer upstream.Close()
	origin, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	auth := func(c *gin.Context) {
		switch c.GetHeader("Authorization") {
		case "Bearer allowed":
			c.Set("id", 101)
		case "Bearer denied":
			c.Set("id", 102)
		default:
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	}
	bridge := registerSurVideoRoutes(engine, origin, "loopback-test", auth, func(c *gin.Context) bool {
		return c.GetInt("id") == 101
	})
	bridge.endpointIDs = map[string]struct{}{"ep-alpha": {}, "ep-beta": {}}
	fallback := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	engine.POST(openAIVideoPath, auth, bridge.routeOpenAISubmit, bridge.limitOpenAISubmit, bridge.dispatch, fallback)
	engine.POST(openAILegacyVideoPath, auth, bridge.dispatch, fallback)
	engine.POST(surVideoTasks, auth, bridge.dispatch, fallback)
	engine.GET(openAIVideoPath+"/:task_id", auth, bridge.dispatch, fallback)
	engine.GET(openAILegacyVideoPath+"/:task_id/content", auth, bridge.dispatch, fallback)
	engine.GET(surVideoTasks+"/:task_id", auth, bridge.dispatch, fallback)
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	for _, tc := range []struct {
		name, method, path, token, model, upstreamPath string
		status                                         int
	}{
		{"standard Seedance", http.MethodPost, openAIVideoPath, "allowed", surVideoModel, openAIVideoPath, 200},
		{"legacy Seedance", http.MethodPost, openAILegacyVideoPath, "allowed", surVideoModel, openAIVideoPath, 200},
		{"Ark Seedance", http.MethodPost, surVideoTasks, "allowed", surVideoModel, surVideoTasks, 200},
		{"Ark registered Endpoint", http.MethodPost, surVideoTasks, "allowed", "ep-alpha", surVideoTasks, 200},
		{"OpenAI second Endpoint", http.MethodPost, openAIVideoPath, "allowed", "ep-beta", openAIVideoPath, 200},
		{"legacy registered Endpoint", http.MethodPost, openAILegacyVideoPath, "allowed", "ep-alpha", openAIVideoPath, 200},
		{"unknown Endpoint fallback", http.MethodPost, surVideoTasks, "allowed", "ep-unregistered", "", 204},
		{"gated Ark Endpoint", http.MethodPost, surVideoTasks, "denied", "ep-alpha", "", 403},
		{"standard H3 fallback", http.MethodPost, openAIVideoPath, "allowed", "MiniMax-H3", "", 204},
		{"legacy H3 fallback", http.MethodPost, openAILegacyVideoPath, "allowed", "MiniMax-H3", "", 204},
		{"Ark H3 fallback", http.MethodPost, surVideoTasks, "allowed", "MiniMax-H3", "", 204},
		{"gated Ark model", http.MethodPost, surVideoTasks, "denied", surVideoModel, "", 403},
		{"gated OpenAI model", http.MethodPost, openAIVideoPath, "denied", surVideoModel, "", 403},
		{"gated OpenAI Endpoint", http.MethodPost, openAIVideoPath, "denied", "ep-alpha", "", 403},
		{"gated legacy model", http.MethodPost, openAILegacyVideoPath, "denied", surVideoModel, "", 403},
		{"gated legacy Endpoint", http.MethodPost, openAILegacyVideoPath, "denied", "ep-alpha", "", 403},
		{"anonymous", http.MethodPost, surVideoTasks, "", surVideoModel, "", 401},
		{"OpenAI query", http.MethodGet, openAIVideoPath + "/" + id, "allowed", "", openAIVideoPath + "/" + id, 200},
		{"Ark query", http.MethodGet, surVideoTasks + "/" + id, "allowed", "", surVideoTasks + "/" + id, 200},
		{"legacy content", http.MethodGet, openAILegacyVideoPath + "/" + id + "/content", "allowed", "", openAIVideoPath + "/" + id + "/content", 200},
		{"unrelated public ID", http.MethodGet, openAIVideoPath + "/task_h3", "allowed", "", "", 204},
		{"gated content account", http.MethodGet, openAILegacyVideoPath + "/" + id + "/content", "denied", "", "", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := ""
			if tc.model != "" {
				body = `{"model":"` + tc.model + `","prompt":"fixture"}`
			}
			req, err := http.NewRequest(tc.method, gateway.URL+tc.path, strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-SurVideo-Owner", "999")
			req.Header.Set(surVideoRequestIDHeader, "untrusted-fixture")
			req.Header.Set(surVideoSubmissionIDHeader, "cgt-abcdefghijklmnopqrstuvwxyz")
			req.Header.Set("Range", "bytes=0-99")
			res, err := gateway.Client().Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			payload, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			require.Equal(t, tc.status, res.StatusCode, string(payload))
			if tc.status == http.StatusForbidden {
				var got struct {
					Error map[string]string `json:"error"`
				}
				require.NoError(t, json.Unmarshal(payload, &got))
				if tc.path == surVideoTasks {
					assert.Equal(t, "AccessDenied", got.Error["code"])
					assert.Equal(t, "Forbidden", got.Error["type"])
				} else {
					assert.Equal(t, "access_denied", got.Error["code"])
					assert.Equal(t, "new_api_error", got.Error["type"])
				}
			}
			if tc.upstreamPath == "" {
				return
			}
			var got map[string]string
			require.NoError(t, json.Unmarshal(payload, &got))
			assert.Equal(t, tc.upstreamPath, got["path"])
			assert.Equal(t, "101", got["owner"])
			assert.Equal(t, "Bearer loopback-test", got["auth"])
			assert.Equal(t, body, got["body"])
			assert.Equal(t, "bytes=0-99", got["range"])
			assert.Equal(t, "gateway-request-fixture", got["requestID"])
			if strings.HasPrefix(tc.upstreamPath, surVideoTasks) {
				assert.Equal(t, "cgt-abcdefghijklmnopqrstuvwxyz", got["submissionID"])
			} else {
				assert.Empty(t, got["submissionID"])
			}
		})
	}

	for _, tc := range []struct{ body, code, param string }{
		{`{"content":[]}`, "MissingParameter", "model"},
		{`{"model":`, "InvalidParameter", "body"},
	} {
		req, err := http.NewRequest(http.MethodPost, gateway.URL+surVideoTasks, strings.NewReader(tc.body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer allowed")
		req.Header.Set("Content-Type", "application/json")
		resp, err := gateway.Client().Do(req)
		require.NoError(t, err)
		var body struct{ Error map[string]string }
		decodeErr := json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		require.NoError(t, decodeErr)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Equal(t, tc.code, body.Error["code"])
		assert.Equal(t, tc.param, body.Error["param"])
		assert.Equal(t, "BadRequest", body.Error["type"])
		assert.Contains(t, body.Error["message"], "gateway-request-fixture")
	}
}
