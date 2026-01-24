package agent

import (
	"context"
	"math"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/carlmjohnson/requests"
)

const metricsPath = "/api/v1/metrics"

// Client is a metrics HTTP client.
type Client struct {
	serverURL    string
	httpClient   *http.Client
	currentDelay time.Duration
}

// NewClient returns a new Client.
func NewClient(serverURL string) *Client {
	return &Client{
		serverURL: serverURL,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		currentDelay: 0,
	}
}

func (c *Client) SendMetrics(ctx context.Context, payload MetricsPayload) error {
	err := requests.
		URL(c.serverURL).
		Path(metricsPath).
		BodyJSON(&payload).
		Client(c.httpClient).
		Fetch(ctx)

	if err != nil {
		c.increaseBackoff()
		return err
	}

	c.resetBackoff()
	return nil
}

func (c *Client) MetricsURL() string {
	return c.serverURL + metricsPath
}

func (c *Client) GetBackoffDelay() time.Duration {
	return c.currentDelay
}

func (c *Client) increaseBackoff() {
	if c.currentDelay == 0 {
		c.currentDelay = MinBackoff
	} else {
		c.currentDelay = time.Duration(math.Min(
			float64(c.currentDelay*2),
			float64(MaxBackoff),
		))
	}
	// Add jitter: +/- 10%
	jitter := float64(c.currentDelay) * 0.1 * (rand.Float64()*2 - 1)
	c.currentDelay += time.Duration(jitter)
}

func (c *Client) resetBackoff() {
	c.currentDelay = 0
}
