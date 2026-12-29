package handler

import (
	"errors"
	"io"
	"kafka-gateway/internal/kafka"
	"net/http"

	"github.com/gin-gonic/gin"
)

type MessageRequest struct {
	Key   string `json:"key,omitempty" example:"user-123"`
	Value string `json:"value" binding:"required" example:"Hello, Kafka!"`
}

type CreateTopicRequest struct {
	NumPartitions     int32 `json:"numPartitions" binding:"required,min=1" example:"3"`
	ReplicationFactor int16 `json:"replicationFactor" binding:"required,min=1" example:"1"`
}

// @Summary Health check endpoint
// @Description Get the health status of the service
// @Tags health
// @Produce json
// @Success 200 {object} map[string]string
// @Router /health [get]
func HealthCheck(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "healthy",
	})
}

// @Summary Readiness check endpoint
// @Description Report whether the service can reach Kafka
// @Tags health
// @Produce json
// @Success 200 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /ready [get]
func Ready(client kafka.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := client.Ping(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not ready", "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	}
}

// bindError reports a request body that could not be read or is not valid.
func bindError(c *gin.Context, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body is too large"})
	case errors.Is(err, io.EOF):
		c.JSON(http.StatusBadRequest, gin.H{"error": "request body is required"})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	}
}

// kafkaError reports a failed Kafka operation with the matching HTTP status.
func kafkaError(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, kafka.ErrInvalidArgument):
		status = http.StatusBadRequest
	case errors.Is(err, kafka.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, kafka.ErrTopicNotFound):
		status = http.StatusNotFound
	case errors.Is(err, kafka.ErrTopicExists):
		status = http.StatusConflict
	case errors.Is(err, kafka.ErrUnavailable):
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, gin.H{"error": err.Error()})
}

// @Summary Publish message to Kafka topic
// @Description Publish a message to a specified Kafka topic
// @Tags kafka
// @Accept json
// @Produce json
// @Param topic path string true "Topic name"
// @Param message body MessageRequest true "Message to publish"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 413 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/v1/publish/{topic} [post]
func PublishMessage(client kafka.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		topic := c.Param("topic")

		var msg MessageRequest
		if err := c.ShouldBindJSON(&msg); err != nil {
			bindError(c, err)
			return
		}

		var key []byte
		if msg.Key != "" {
			key = []byte(msg.Key)
		}

		err := client.PublishMessage(topic, key, []byte(msg.Value))
		if err != nil {
			kafkaError(c, err)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"status":  "success",
			"message": "Message published successfully",
			"topic":   topic,
		})
	}
}

// @Summary List all Kafka topics
// @Description Get a list of all available Kafka topics
// @Tags kafka
// @Produce json
// @Success 200 {object} map[string][]string
// @Failure 500 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/v1/topics [get]
func ListTopics(client kafka.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		topics, err := client.ListTopics()
		if err != nil {
			kafkaError(c, err)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"topics": topics,
		})
	}
}

// @Summary Get topic partitions
// @Description Get partition information for a specific Kafka topic
// @Tags kafka
// @Produce json
// @Param topic path string true "Topic name"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/v1/topics/{topic}/partitions [get]
func GetTopicPartitions(client kafka.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		topic := c.Param("topic")

		partitions, err := client.GetTopicPartitions(topic)
		if err != nil {
			kafkaError(c, err)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"topic":      topic,
			"partitions": partitions,
		})
	}
}

// @Summary Create a new Kafka topic
// @Description Create a new topic with specified partitions and replication factor
// @Tags kafka
// @Accept json
// @Produce json
// @Param topic path string true "Topic name"
// @Param request body CreateTopicRequest true "Topic configuration"
// @Success 201 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Failure 409 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/v1/topics/{topic} [post]
func CreateTopic(client kafka.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		topic := c.Param("topic")

		var req CreateTopicRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			bindError(c, err)
			return
		}

		err := client.CreateTopic(topic, req.NumPartitions, int32(req.ReplicationFactor))
		if err != nil {
			kafkaError(c, err)
			return
		}

		c.JSON(http.StatusCreated, gin.H{
			"status":  "success",
			"message": "Topic created successfully",
			"topic":   topic,
		})
	}
}
