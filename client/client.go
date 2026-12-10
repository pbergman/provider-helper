package client

import (
	"net/http"
	"sync"

	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider"
)

type ApiClient interface {
	provider.Client
	provider.ZoneAwareClient
}

func NewClient(config Config) ApiClient {

	var object = &client{
		buf: NewBufPool(),
	}

	var transporter = http.DefaultTransport

	if v, ok := config.(clientutils.DebugConfig); ok {
		transporter = clientutils.NewDebugTransport(transporter, v)
	}

	object.client = &http.Client{
		Transport: clientutils.NewRetryTransport(
			clientutils.NewTransportHandler(
				transporter,
				clientutils.BaseURIModifier(config.GetBaseUri()),
				clientutils.UserAgentModifier[client](config.GetUserAgent()),
				clientutils.JSONHeadersModifier(),
				func(request *http.Request) error {
					request.Header.Set("Authorization", "Bearer "+config.GetApiToken())
					return nil
				},
			),
			config,
			clientutils.NewDebugLogger(
				config,
				clientutils.OutputVerbose,
			),
			RetryAfterDelay,
		),
	}

	return object
}

type client struct {
	client *http.Client
	buf    *sync.Pool
}

var (
	_ provider.Client          = (*client)(nil)
	_ provider.ZoneAwareClient = (*client)(nil)
)
