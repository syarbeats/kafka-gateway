package kafka

import (
	"errors"
	"fmt"
	"net"

	"github.com/IBM/sarama"
)

// Errors returned by Client wrap one of these when the cause is known, so that
// the HTTP and gRPC servers can report the same failure in the same way.
var (
	ErrUnavailable     = errors.New("kafka is unavailable")
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTopicNotFound   = errors.New("topic not found")
	ErrTopicExists     = errors.New("topic already exists")
	ErrForbidden       = errors.New("not authorized by kafka")
)

var causes = []struct {
	kind   error
	causes []error
}{
	{ErrTopicNotFound, []error{sarama.ErrUnknownTopicOrPartition}},
	{ErrTopicExists, []error{sarama.ErrTopicAlreadyExists}},
	{ErrInvalidArgument, []error{
		sarama.ErrInvalidTopic, sarama.ErrInvalidPartitions, sarama.ErrInvalidReplicationFactor,
		sarama.ErrMessageSizeTooLarge, sarama.ErrPolicyViolation,
	}},
	{ErrForbidden, []error{sarama.ErrTopicAuthorizationFailed, sarama.ErrClusterAuthorizationFailed}},
	{ErrUnavailable, []error{
		sarama.ErrOutOfBrokers, sarama.ErrClosedClient, sarama.ErrNotConnected, sarama.ErrShuttingDown,
		sarama.ErrControllerNotAvailable, sarama.ErrLeaderNotAvailable, sarama.ErrNotLeaderForPartition,
		sarama.ErrBrokerNotAvailable, sarama.ErrRequestTimedOut, sarama.ErrNotEnoughReplicas,
	}},
}

// wrap adds context to err and marks it with the matching error kind, if any.
func wrap(action string, err error) error {
	for _, c := range causes {
		for _, cause := range c.causes {
			if errors.Is(err, cause) {
				return fmt.Errorf("failed to %s: %w: %w", action, c.kind, err)
			}
		}
	}

	// Sarama reports a message above its size limit as a configuration error.
	var tooLarge sarama.ConfigurationError
	if errors.As(err, &tooLarge) {
		return fmt.Errorf("failed to %s: %w: %w", action, ErrInvalidArgument, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return fmt.Errorf("failed to %s: %w: %w", action, ErrUnavailable, err)
	}
	return fmt.Errorf("failed to %s: %w", action, err)
}
