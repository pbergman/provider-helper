package hostinger

import (
	"fmt"
	"net/url"

	"github.com/pbergman/provider"
)

func (c *Provider) GetBaseUri() *url.URL {

	if nil == c.BaseUri {
		return nil
	}

	return (*url.URL)(c.BaseUri)
}

func (c *Provider) GetApiToken() string {
	return c.ApiToken
}

func (c *Provider) GetMaxAttempts() int {
	return c.MaxAttempts
}

func (c *Provider) GetRetryCodes() []int {
	return c.RetryCodes
}

func (c *Provider) Log(level provider.OutputLevel, message string, args ...any) {
	if nil != c.DebugOut && level <= c.DebugLevel {
		_, _ = fmt.Fprintf(c.DebugOut, message, args...)
	}
}

func (c *Provider) GetUserAgent() string {
	return c.UserAgent
}
