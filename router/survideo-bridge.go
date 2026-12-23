package router

import (
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

const (
	openAIVideoPath       = "/v1/videos"
	openAILegacyVideoPath = "/v1/videos/generations"
	surVideoOpenAISubmit  = "survideo_openai_submit"
)

var surVideoPublicTaskID = regexp.MustCompile(`^cgt-[a-z2-7]{26}$`)
var videoBridgeRateLimit = middleware.ModelRequestRateLimit()
var nativeVideoEndpointLimit = middleware.TaskPluginEndpointOnly(videoBridgeRateLimit)
var nativeVideoEndpoint = middleware.RouteTaskPluginEndpoint()

type surVideoBridge struct {
	allowed     surVideoGate
	endpointIDs map[string]struct{}
	forward     func(*gin.Context, string, string)
}

func surVideoSubmitModel(c *gin.Context) (string, error) {
	var body struct {
		Model string `json:"model" form:"model"`
	}
	if err := common.UnmarshalBodyReusable(c, &body); err != nil {
		if cached, err := common.GetBodyStorage(c); err == nil {
			c.Request.Body = io.NopCloser(cached)
		}
		return "", err
	}
	return body.Model, nil
}

func (b *surVideoBridge) registeredModel(model string) bool {
	_, registered := b.endpointIDs[model]
	return model == surVideoModel || registered
}

func (b *surVideoBridge) targetsModel(c *gin.Context) bool {
	if b == nil {
		return false
	}
	model, err := surVideoSubmitModel(c)
	return err == nil && b.registeredModel(model)
}

func (b *surVideoBridge) targetsArkModel(c *gin.Context) bool {
	model, err := surVideoSubmitModel(c)
	if err != nil || model == "" {
		if b.allowed(c) {
			switch {
			case common.IsRequestBodyTooLargeError(err):
				surVideoArkError(c, http.StatusBadRequest, "RequestBodyTooLarge", "body", "The request body exceeds the allowed size")
			case err != nil:
				surVideoArkError(c, http.StatusBadRequest, "InvalidParameter", "body", "Expected a JSON request body")
			default:
				surVideoArkError(c, http.StatusBadRequest, "MissingParameter", "model", "model: required")
			}
		}
		return false
	}
	return b.registeredModel(model)
}

func (b *surVideoBridge) routeOpenAISubmit(c *gin.Context) {
	if b.targetsModel(c) {
		if !b.allowed(c) {
			surVideoAccessDenied(c)
			return
		}
		c.Set(surVideoOpenAISubmit, true)
		return
	}
	nativeVideoEndpoint(c)
}

func (b *surVideoBridge) limitOpenAISubmit(c *gin.Context) {
	if c.GetBool(surVideoOpenAISubmit) {
		videoBridgeRateLimit(c)
		return
	}
	nativeVideoEndpointLimit(c)
}

func (b *surVideoBridge) dispatch(c *gin.Context) {
	if b == nil {
		return
	}
	path := c.Request.URL.Path
	if c.Request.Method == http.MethodPost {
		switch path {
		case openAIVideoPath:
			if !c.GetBool(surVideoOpenAISubmit) {
				return
			}
		case openAILegacyVideoPath:
			if !b.targetsModel(c) {
				return
			}
		case surVideoTasks:
			if !b.targetsArkModel(c) {
				return
			}
		default:
			return
		}
		if path != surVideoTasks {
			path = openAIVideoPath
		}
	} else {
		var upstreamPath string
		for _, prefix := range []string{surVideoTasks, openAILegacyVideoPath, openAIVideoPath} {
			remainder, ok := strings.CutPrefix(path, prefix+"/")
			if !ok {
				continue
			}
			id, tail, hasSuffix := strings.Cut(remainder, "/")
			if !surVideoPublicTaskID.MatchString(id) {
				continue
			}
			if prefix == surVideoTasks && !hasSuffix {
				upstreamPath = path
			} else if prefix != surVideoTasks {
				if !hasSuffix {
					upstreamPath = openAIVideoPath + "/" + id
				} else if tail == "content" {
					upstreamPath = openAIVideoPath + "/" + id + "/content"
				}
			}
			break
		}
		if upstreamPath == "" {
			return
		}
		path = upstreamPath
	}
	if !b.allowed(c) {
		if c.Request.Method == http.MethodPost {
			surVideoAccessDenied(c)
			return
		}
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NotFound", "message": "Video generation task not found"}})
		return
	}
	if c.Request.Method == http.MethodPost {
		if !checkSurVideoSubmitQuota(c) {
			return
		}
	}
	c.Abort()
	b.forward(c, path, strconv.Itoa(c.GetInt("id")))
}

func surVideoAccessDenied(c *gin.Context) {
	message := common.MessageWithRequestId("Video generation model is unavailable for this API key", c.GetString(common.RequestIdKey))
	detail := gin.H{"code": "AccessDenied", "type": "Forbidden", "message": message, "param": ""}
	switch c.Request.URL.Path {
	case openAIVideoPath, openAILegacyVideoPath:
		detail["code"] = "access_denied"
		detail["type"] = "new_api_error"
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": detail})
}

func (b *surVideoBridge) registerRootAliases(router *gin.Engine) {
	ark := router.Group("", middleware.RouteTag("relay"), middleware.TokenAuthWithUnauthorizedResponse(surVideoUnauthorized))
	ark.GET(surVideoTasks, func(c *gin.Context) {
		if !b.allowed(c) {
			surVideoAccessDenied(c)
			return
		}
		b.forward(c, surVideoTasks, strconv.Itoa(c.GetInt("id")))
	})
	ark.DELETE(surVideoTasks+"/:task_id", b.dispatch, func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NotFound", "message": "Video generation task not found"}})
	})

	legacy := router.Group(openAILegacyVideoPath, middleware.RouteTag("relay"), middleware.TokenAuth())
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		legacy.Handle(method, "/:task_id/content", b.dispatch, controller.VideoProxy)
	}
}
