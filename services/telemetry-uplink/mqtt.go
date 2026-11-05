package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const (
	// QoS 1: broker potwierdza kazda paczke (PUBACK), bez potwierdzenia paczka jest wysylana ponownie
	qos = 1
	// Maksymalny czas oczekiwania na PUBACK, potem paczka idzie jeszcze raz (moze dojsc dwa razy).
	publishTimeout = 10 * time.Second
	// Co ile sprawdzamy polaczenie, gdy broker jest niedostepny.
	retryDelay = time.Second
)

func newMQTTClient(broker, clientID string) mqtt.Client {
	opts := mqtt.NewClientOptions().
		AddBroker(broker).
		SetClientID(clientID).
		// Zalegle paczki trzyma batchQueue, sesja brokera nie jest potrzebna.
		SetCleanSession(true).
		SetKeepAlive(10 * time.Second).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(2 * time.Second).
		SetMaxReconnectInterval(10 * time.Second).
		SetOnConnectHandler(func(mqtt.Client) {
			slog.Info("connected to MQTT broker", "broker", broker)
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			slog.Warn("lost connection to MQTT broker, reconnecting", "broker", broker, "err", err)
		})
	return mqtt.NewClient(opts)
}

// publisher wysyla paczki z kolejki po kolei, kazda czeka na potwierdzenie brokera.
// Paczka zostaje w kolejce, dopoki broker jej nie potwierdzi, wiec przy zerwaniu polaczenia
// nic nie ginie (poza paczkami wyrzuconymi z pelnej kolejki). Dostarczenie at-least-once.
type publisher struct {
	client   mqttClient
	topic    string
	queue    *batchQueue
	draining atomic.Bool

	// published liczy kazde wywolanie Publish (takze ponowne), acked paczki potwierdzone przez broker
	published, acked *status.Counter
	retryDelay       time.Duration
}

// mqttClient to czesc mqtt.Client, ktorej uzywa publisher (mqtt.Client ja spelnia).
type mqttClient interface {
	Publish(topic string, qos byte, retained bool, payload any) mqtt.Token
	IsConnectionOpen() bool
}

func newPublisher(client mqttClient, topic string, queue *batchQueue) *publisher {
	return &publisher{
		client: client, topic: topic, queue: queue,
		published: &status.Counter{}, acked: &status.Counter{}, retryDelay: retryDelay,
	}
}

// drain konczy run, gdy tylko kolejka bedzie pusta.
func (p *publisher) drain() {
	p.draining.Store(true)
	p.queue.wake()
}

// run wysyla paczki do anulowania ctx albo do oproznienia kolejki po drain.
func (p *publisher) run(ctx context.Context) {
	failures := 0
	for {
		b, ok := p.queue.peek()
		if !ok {
			if p.draining.Load() {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-p.queue.notify:
			}
			continue
		}

		if !p.client.IsConnectionOpen() {
			// ponowne laczenie robi paho w tle
			if !sleep(ctx, p.retryDelay) {
				return
			}
			continue
		}

		if err := p.publish(ctx, b.payload); err != nil {
			if ctx.Err() != nil {
				return
			}
			failures++
			if failures == 1 || failures%30 == 0 {
				slog.Warn("publishing batch failed, retrying", "topic", p.topic, "frames", b.frames, "attempt", failures, "err", err)
			}
			if !sleep(ctx, p.retryDelay) {
				return
			}
			continue
		}
		failures = 0
		p.acked.Add(1)
		p.queue.remove(b.seq)
		slog.Debug("batch published", "topic", p.topic, "frames", b.frames, "bytes", len(b.payload))
	}
}

func (p *publisher) publish(ctx context.Context, payload []byte) error {
	p.published.Add(1)
	tok := p.client.Publish(p.topic, qos, false, payload)
	timer := time.NewTimer(publishTimeout)
	defer timer.Stop()
	select {
	case <-tok.Done():
		return tok.Error()
	case <-timer.C:
		return errors.New("no PUBACK from broker")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sleep czeka d albo do anulowania ctx, zwraca false przy anulowaniu.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
