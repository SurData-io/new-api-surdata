package router

import (
	"bytes"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
)

const surVideoCallbackCheckPrefix = "/_survideo_acceptance/"

func registerSurVideoCallbackCheck(router *gin.Engine, origin, token string) {
	if origin == "" && token == "" {
		return
	}
	upstream, err := url.Parse(origin)
	key, keyErr := hex.DecodeString(token)
	if err != nil || !validSurVideoOrigin(upstream) || keyErr != nil || len(key) != 24 {
		log.Print("SurVideo callback check route disabled: invalid settings")
		return
	}
	destination := upstream.JoinPath(surVideoCallbackCheckPrefix, token).String()
	client := &http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	router.POST(surVideoPrefix+surVideoCallbackCheckPrefix+token, func(c *gin.Context) {
		defer c.Request.Body.Close()
		const maxEvent = 32 << 10
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxEvent+1))
		if err != nil || len(body) == 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		if len(body) > maxEvent {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, destination, bytes.NewReader(body))
		if err != nil {
			c.Status(http.StatusBadGateway)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-SurVideo-Callback-ID", c.GetHeader("X-SurVideo-Callback-ID"))
		response, err := client.Do(req)
		if err != nil {
			c.Status(http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		c.Status(response.StatusCode)
	})
}
