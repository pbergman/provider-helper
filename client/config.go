package client

import (
	"net/url"

	"github.com/pbergman/provider"
)

type Config interface {
	GetBaseUri() *url.URL
	GetApiToken() string
	GetUserAgent() string
	GetMaxAttempts() int
	GetRetryCodes() []int

	provider.DebugConfig
}

type Logger interface {
	Log(level provider.OutputLevel, message string, args ...any)
}
