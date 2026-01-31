package publisher

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Config holds MQTT settings (wire up via flags/env in main.go)
type MQTTConfig struct {
	BrokerURL string // e.g. tcp://mosquitto:1883
	Topic     string // e.g. wx/stations/taastrup/obs
	ClientID  string
	Username  string
	Password  string
	QoS       byte   // 0,1,2
	Retain    bool
}

type MQTTPublisher struct {
	cfg    MQTTConfig
	client mqtt.Client
}

func NewMQTTPublisher(cfg MQTTConfig) (*MQTTPublisher, error) {
	opts := mqtt.NewClientOptions()
	opts.AddBroker(cfg.BrokerURL)
	opts.SetClientID(cfg.ClientID)
	if cfg.Username != "" {
		opts.SetUsername(cfg.Username)
		opts.SetPassword(cfg.Password)
	}
	// sensible defaults
	opts.SetOrderMatters(false)
	opts.SetConnectTimeout(5 * time.Second)
	opts.SetKeepAlive(30 * time.Second)
	opts.SetPingTimeout(5 * time.Second)
	opts.AutoReconnect = true
	opts.OnConnectionLost = func(_ mqtt.Client, err error) {
		log.Printf("[mqtt] connection lost: %v", err)
	}
	opts.OnConnect = func(_ mqtt.Client) {
		log.Printf("[mqtt] connected: %s", cfg.BrokerURL)
	}

	client := mqtt.NewClient(opts)
	token := client.Connect()
	if !token.WaitTimeout(10 * time.Second) || token.Error() != nil {
		return nil, fmt.Errorf("mqtt connect: %w", token.Error())
	}

	return &MQTTPublisher{cfg: cfg, client: client}, nil
}

func (p *MQTTPublisher) Close() {
	if p.client != nil && p.client.IsConnectionOpen() {
		p.client.Disconnect(250)
	}
}

// ObsPayload is the JSON we publish for WeeWX-MQTTSubscribe.
// Keep names/units WeeWX-friendly: °C, m/s, hPa, %, mm increments.
type ObsPayload struct {
	DateTime    int64    `json:"dateTime"`              // epoch seconds
	OutTemp     *float64 `json:"outTemp,omitempty"`     // °C
	OutHumidity *float64 `json:"outHumidity,omitempty"` // %
	WindSpeed   *float64 `json:"windSpeed,omitempty"`   // m/s
	WindDir     *float64 `json:"windDir,omitempty"`     // degrees
	Barometer   *float64 `json:"barometer,omitempty"`   // hPa
	Rain        *float64 `json:"rain,omitempty"`        // mm increment since last obs
	RainTotal   *float64 `json:"rain_total,omitempty"`  // mm running total (optional)
	StationID   string   `json:"station_id,omitempty"`
}

// PublishObservation marshals to JSON and publishes.
func (p *MQTTPublisher) PublishObservation(ctx context.Context, obs ObsPayload) error {
	if obs.DateTime == 0 {
		obs.DateTime = time.Now().Unix()
	}
	b, err := json.Marshal(obs)
	if err != nil {
		return err
	}
	tok := p.client.Publish(p.cfg.Topic, p.cfg.QoS, p.cfg.Retain, b)
	if !tok.WaitTimeout(5 * time.Second) || tok.Error() != nil {
		return fmt.Errorf("mqtt publish: %w", tok.Error())
	}
	return nil
}

// Helper: read env with default (useful until flags are wired)
func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type Publisher interface {
	Publish(payload []byte) error
}

func (p *MQTTPublisher) Publish(payload []byte) error {
	tok := p.client.Publish(p.cfg.Topic, p.cfg.QoS, p.cfg.Retain, payload)
	if !tok.WaitTimeout(5 * time.Second) || tok.Error() != nil {
		return fmt.Errorf("mqtt publish: %w", tok.Error())
	}
	return nil
}
