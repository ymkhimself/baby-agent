package server

import (
	"errors"
	"log"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"gorm.io/gorm"

	"github.com/ymkhimself/baby-agent/observe"
	"github.com/ymkhimself/baby-agent/types"
	"github.com/ymkhimself/baby-agent/vo"
)

func NewRouter(s *Server, metrics *observe.Metrics) *gin.Engine {
	g := gin.Default()
	g.Use(observe.Middleware(metrics))
	g.GET("/metrics", gin.WrapH(promhttp.Handler()))

	api := g.Group("/api")
	api.GET("/trace/:trace_id", s.getTrace)
	api.POST("/conversation", s.createConversation)
	api.GET("/conversation", s.listConversations)
	api.PATCH("/conversation/:conversation_id", s.renameConversation)
	api.DELETE("/conversation/:conversation_id", s.deleteConversation)
	api.POST("/conversation/:conversation_id/message", s.createMessage)
	api.GET("/conversation/:conversation_id/message", s.listMessages)

	// 生产模式下如果已经构建了前端（frontend/dist），直接由 Go 服务托管。
	if info, err := os.Stat("frontend/dist"); err == nil && info.IsDir() {
		g.Static("/assets", "frontend/dist/assets")
		g.GET("/", func(c *gin.Context) {
			c.File("frontend/dist/index.html")
		})
	}

	return g
}

// POST /conversation
func (s *Server) createConversation(c *gin.Context) {
	var req vo.CreateConversationReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, vo.Err(400, err.Error()))
		return
	}

	result, err := s.CreateConversation(req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, err.Error()))
		return
	}

	c.JSON(http.StatusOK, vo.OK(result))
}

// GET /conversation
func (s *Server) listConversations(c *gin.Context) {
	userID := c.Query("user_id")

	result, err := s.ListConversations(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, err.Error()))
		return
	}

	c.JSON(http.StatusOK, vo.OK(result))
}

// PATCH /conversation/:conversation_id
func (s *Server) renameConversation(c *gin.Context) {
	conversationID := c.Param("conversation_id")

	var req vo.UpdateConversationReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, vo.Err(400, err.Error()))
		return
	}

	result, err := s.RenameConversation(conversationID, req.Title)
	if err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, err.Error()))
		return
	}

	c.JSON(http.StatusOK, vo.OK(result))
}

// DELETE /conversation/:conversation_id
func (s *Server) deleteConversation(c *gin.Context) {
	conversationID := c.Param("conversation_id")

	if err := s.DeleteConversation(conversationID); err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, err.Error()))
		return
	}

	c.JSON(http.StatusOK, vo.OK(map[string]any{"conversation_id": conversationID}))
}

// GET /conversation/:conversation_id/message
func (s *Server) listMessages(c *gin.Context) {
	conversationID := c.Param("conversation_id")

	result, err := s.ListMessages(conversationID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, err.Error()))
		return
	}

	c.JSON(http.StatusOK, vo.OK(result))
}

// POST /conversation/:conversation_id/message
// 创建新消息并 SSE 流式输出 agent 响应
func (s *Server) createMessage(c *gin.Context) {
	conversationID := c.Param("conversation_id")

	var req vo.CreateMessageReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, vo.Err(400, err.Error()))
		return
	}

	eventCh := make(chan vo.SSEMessageVO, 64)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")

	ctx := c.Request.Context()
	go func() {
		defer close(eventCh)
		if err := s.CreateMessage(ctx, conversationID, req, eventCh); err != nil {
			errMsg := err.Error()
			// The client may already be gone; never block the producer on a
			// channel nobody is reading.
			select {
			case eventCh <- vo.SSEMessageVO{Event: types.EventError, Content: &errMsg}:
			case <-ctx.Done():
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			log.Println("Client disconnected, stopping SSE stream.")
			return
		case e, ok := <-eventCh:
			if !ok {
				return
			}
			c.SSEvent("message", e)
			c.Writer.Flush()
		}
	}
}

func (s *Server) getTrace(c *gin.Context) {
	tr, err := s.GetTrace(c.Param("trace_id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, vo.Err(404, "trace not found"))
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, vo.Err(500, "failed to load trace"))
		return
	}
	c.JSON(http.StatusOK, vo.OK(tr))
}
