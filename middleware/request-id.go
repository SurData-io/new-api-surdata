package middleware

import (
	"context"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

func RequestId() func(c *gin.Context) {
	return func(c *gin.Context) {
		id := common.NewRequestId()
		c.Set(common.RequestIdKey, id)
		ctx := context.WithValue(c.Request.Context(), common.RequestIdKey, id)
		c.Request = c.Request.WithContext(ctx)
		c.Header(common.RequestIdKey, id)
		const arkVideoTasks = "/api/v3/contents/generations/tasks"
		const v8Videos = "/v8/videos/generations"
		const v1LegacyVideos = "/v1/video/generations"
		path := strings.TrimPrefix(c.Request.URL.Path, "/survideo")
		if path == arkVideoTasks || strings.HasPrefix(path, arkVideoTasks+"/") ||
			path == v8Videos || strings.HasPrefix(path, v8Videos+"/") ||
			path == v1LegacyVideos || strings.HasPrefix(path, v1LegacyVideos+"/") {
			c.Header("X-Request-ID", id)
		}
		c.Next()
	}
}
