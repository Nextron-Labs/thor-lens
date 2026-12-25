package llm

import (
	"context"
	"errors"
)

// connectionCheckTokens bounds the answer of a connection check. A reasoning
// model may spend all of it before it writes a word, which still shows that
// the endpoint, the key and the model work.
const connectionCheckTokens = 256

// CheckConnection sends the provider one short request without case data. It
// returns nil when the model answered, even without text, and otherwise the
// error a run would meet.
func CheckConnection(ctx context.Context, provider Provider, config ProviderConfig) error {
	config.MaxTokens = connectionCheckTokens
	config.RetryAttempts = 1
	client, err := NewClient(provider, config)
	if err != nil {
		return err
	}
	_, err = client.Chat(ctx, "You check a connection.", "Reply with the word OK.")
	if errors.Is(err, errEmptyResponseContent) && !errors.Is(err, errNotAChatAnswer) {
		return nil
	}
	return err
}
