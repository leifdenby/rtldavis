package publisher

import (
	"bytes"
	"fmt"
	"net/http"
)

type GraphitePublisher struct {
	serverURL string
}

func NewGraphitePublisher(serverURL string) *GraphitePublisher {
	return &GraphitePublisher{serverURL: serverURL}
}

func (gp *GraphitePublisher) Publish(payload []byte) error {
	resp, err := http.Post(gp.serverURL, "application/json", bytes.NewBuffer(payload))
	if err != nil {
		return fmt.Errorf("error POSTing data to Graphite: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("server returned non-Created status: %s", resp.Status)
	}
	return nil
}
