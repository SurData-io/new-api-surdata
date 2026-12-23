package router

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	surVideoPrefix             = "/survideo"
	surVideoAssets             = "/assets"
	surVideoTasks              = "/api/v3/contents/generations/tasks"
	surVideoV8Path             = "/v8/videos/generations"
	surVideoV1LegacyPath       = "/v1/video/generations"
	surVideoModel              = "doubao-seedance-2-5-260628"
	surVideoH3Model            = "MiniMax-H3"
	surVideoRequestIDHeader    = "X-SurVideo-Request-Id"
	surVideoSubmissionIDHeader = "X-SurVideo-Submission-ID"
)

func isSurVideoV8Path(path string) bool {
	return path == surVideoV8Path || strings.HasPrefix(path, surVideoV8Path+"/") ||
		path == surVideoPrefix+surVideoV8Path || strings.HasPrefix(path, surVideoPrefix+surVideoV8Path+"/") ||
		path == surVideoV1LegacyPath || strings.HasPrefix(path, surVideoV1LegacyPath+"/") ||
		path == surVideoPrefix+surVideoV1LegacyPath || strings.HasPrefix(path, surVideoPrefix+surVideoV1LegacyPath+"/")
}

type surVideoGate func(*gin.Context) bool

func SetSurVideoRouter(router *gin.Engine) *surVideoBridge {
	base := os.Getenv("SURVIDEO_PILOT_URL")
	if base == "" {
		return nil
	}
	upstream, err := url.Parse(base)
	channel, channelErr := strconv.Atoi(os.Getenv("SURVIDEO_PILOT_CHANNEL_ID"))
	users := make(map[int]struct{})
	for _, value := range strings.Split(os.Getenv("SURVIDEO_PILOT_USER_IDS"), ",") {
		id, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || id <= 0 {
			log.Print("SurVideo pilot route disabled: invalid test user ID")
			return nil
		}
		users[id] = struct{}{}
	}
	key := strings.TrimSpace(os.Getenv("SURVIDEO_PILOT_GATEWAY_KEY"))
	if err != nil || !validSurVideoOrigin(upstream) || channelErr != nil || channel <= 0 || key == "" {
		log.Print("SurVideo pilot route disabled: incomplete or invalid settings")
		return nil
	}

	channels := func(c *gin.Context) bool {
		_, enabled := users[c.GetInt("id")]
		if !enabled {
			return false
		}
		if c.GetBool("token_model_limit_enabled") {
			allowed, ok := c.Get("token_model_limit")
			models, valid := allowed.(map[string]bool)
			if !ok || !valid {
				return false
			}
			if isSurVideoV8Path(c.Request.URL.Path) {
				if !models[surVideoModel] && !models[surVideoH3Model] && !models["minimax-h3"] {
					return false
				}
			} else if !models[surVideoModel] {
				return false
			}
		}
		group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		entry, err := model.CacheGetChannel(channel)
		return err == nil && entry != nil && entry.Status == common.ChannelStatusEnabled &&
			model.IsChannelEnabledForGroupModel(group, surVideoModel, channel)
	}
	bridge := registerSurVideoRoutes(router, upstream, key, middleware.TokenAuthWithUnauthorizedResponse(surVideoUnauthorized), channels)
	bridge.endpointIDs = make(map[string]struct{})
	for _, value := range strings.Split(os.Getenv("SURVIDEO_PILOT_ENDPOINT_IDS"), ",") {
		id := strings.TrimSpace(value)
		if id == "" {
			continue
		}
		if !strings.HasPrefix(id, "ep-") || len(id) == len("ep-") || strings.ContainsAny(id, " \t\r\n") {
			log.Print("Ignored invalid SurVideo pilot Endpoint ID")
			continue
		}
		bridge.endpointIDs[id] = struct{}{}
	}
	bridge.registerRootAliases(router)
	registerSurVideoCallbackCheck(router, os.Getenv("SURVIDEO_PILOT_CALLBACK_CHECK_ORIGIN"), os.Getenv("SURVIDEO_PILOT_CALLBACK_CHECK_TOKEN"))
	registerSurVideoBilling(router, upstream, key, channel)
	return bridge
}

func surVideoUnauthorized(c *gin.Context) {
	surVideoArkError(c, http.StatusUnauthorized, "AuthenticationError", "", "The API key in the request is missing or invalid.")
}

func surVideoArkError(c *gin.Context, status int, code, param, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"code": code, "param": param,
		"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
		"type":    strings.ReplaceAll(http.StatusText(status), " ", ""),
	}})
}

func validSurVideoOrigin(upstream *url.URL) bool {
	if upstream == nil || upstream.Scheme != "http" || upstream.User != nil ||
		upstream.Path != "" || upstream.RawQuery != "" || upstream.ForceQuery || upstream.Fragment != "" {
		return false
	}
	host, err := netip.ParseAddr(upstream.Hostname())
	return err == nil && host.IsLoopback() && upstream.Port() != ""
}

func registerSurVideoRoutes(router *gin.Engine, upstream *url.URL, key string, auth gin.HandlerFunc, allowed surVideoGate) *surVideoBridge {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(upstream)
			req.Out.URL.RawPath = ""
			req.Out.Header = make(http.Header)
			for _, name := range []string{"Accept", "Content-Type", "Idempotency-Key", "Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
				for _, value := range req.In.Header.Values(name) {
					req.Out.Header.Add(name, value)
				}
			}
			if owner := req.In.Header.Get("X-SurVideo-Owner"); owner != "" {
				req.Out.Header.Set("X-SurVideo-Owner", owner)
				req.Out.Header.Set("Authorization", "Bearer "+key)
				id := req.In.Header.Get(surVideoSubmissionIDHeader)
				if surVideoPublicTaskID.MatchString(id) &&
					((req.In.Method == http.MethodPost && req.In.URL.Path == surVideoTasks) ||
						(req.In.Method == http.MethodGet && req.In.URL.Path == surVideoTasks+"/"+id)) {
					req.Out.Header.Set(surVideoSubmissionIDHeader, id)
				}
				if id := req.In.Header.Get(surVideoRequestIDHeader); id != "" {
					req.Out.Header.Set(surVideoRequestIDHeader, id)
				}
				for _, name := range []string{surVideoTokenIDHeader, surVideoGroupHeader, surVideoProtocolHeader, surVideoRequestPathHeader} {
					if v := req.In.Header.Get(name); v != "" {
						req.Out.Header.Set(name, v)
					}
				}
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"ServiceUnavailable","message":"Video generation service is unavailable"}}`))
		},
	}

	forward := func(c *gin.Context, path, owner string) {
		req := c.Request.Clone(c.Request.Context())
		req.URL.Path = path
		req.URL.RawPath = ""
		req.Header.Del("X-SurVideo-Owner")
		req.Header.Del(surVideoRequestIDHeader)
		if owner != "" {
			req.Header.Set("X-SurVideo-Owner", owner)
			if id := c.GetString(common.RequestIdKey); id != "" {
				req.Header.Set(surVideoRequestIDHeader, id)
			}
			attachSurVideoBillingHeaders(c, req)
		}
		proxy.ServeHTTP(c.Writer, req)
	}

	tasks := router.Group(surVideoPrefix, middleware.RouteTag("relay"), auth)
	handleOwned := func(resource string) gin.HandlerFunc {
		return func(c *gin.Context) {
			user := c.GetInt("id")
			if user <= 0 || !allowed(c) {
				surVideoAccessDenied(c)
				return
			}
			if c.Request.Method == http.MethodPost && resource != surVideoAssets {
				if !checkSurVideoSubmitQuota(c) {
					return
				}
			}
			path := resource
			if id := c.Param("id"); id != "" {
				path += "/" + id
			}
			forward(c, path, strconv.Itoa(user))
		}
	}
	handleTask := handleOwned(surVideoTasks)
	tasks.POST(surVideoTasks, middleware.SystemPerformanceCheck(), middleware.ModelRequestRateLimit(), handleTask)
	tasks.GET(surVideoTasks, handleTask)
	tasks.GET(surVideoTasks+"/:id", handleTask)
	tasks.DELETE(surVideoTasks+"/:id", handleTask)

	handleAsset := handleOwned(surVideoAssets)
	tasks.POST(surVideoAssets, middleware.SystemPerformanceCheck(), middleware.ModelRequestRateLimit(), handleAsset)
	tasks.GET(surVideoAssets+"/:id", handleAsset)
	tasks.HEAD(surVideoAssets+"/:id", handleAsset)
	tasks.DELETE(surVideoAssets+"/:id", handleAsset)

	handleV8 := handleOwned(surVideoV8Path)
	tasks.POST(surVideoV8Path, middleware.SystemPerformanceCheck(), middleware.ModelRequestRateLimit(), handleV8)
	tasks.GET(surVideoV8Path+"/:id", handleV8)
	handleV1Legacy := handleOwned(surVideoV1LegacyPath)
	tasks.POST(surVideoV1LegacyPath, middleware.SystemPerformanceCheck(), middleware.ModelRequestRateLimit(), handleV1Legacy)
	tasks.GET(surVideoV1LegacyPath+"/:id", handleV1Legacy)

	rootV8 := router.Group("", middleware.RouteTag("relay"), auth)
	rootV8.POST(surVideoV8Path, middleware.SystemPerformanceCheck(), middleware.ModelRequestRateLimit(), handleV8)
	rootV8.GET(surVideoV8Path+"/:id", handleV8)

	download := func(c *gin.Context) {
		forward(c, "/mock-media/"+c.Param("key")+"/"+c.Param("file"), "")
	}
	router.GET(surVideoPrefix+"/mock-media/:key/:file", download)
	router.HEAD(surVideoPrefix+"/mock-media/:key/:file", download)
	return &surVideoBridge{allowed: allowed, forward: forward}
}
