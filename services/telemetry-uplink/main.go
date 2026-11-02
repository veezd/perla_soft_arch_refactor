// telemetry-uplink subskrybuje wszystkie ramki z can-bridge i co send-interval wysyla je
// jedna paczka przez lokalny broker MQTT (mosquitto) do pitstopu. Paczka zachowuje format
// JSON starego API WebSocket (tablica wiadomosci "update"), wiec telemetria w pitstopie
// dziala bez zmian.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

const (
	// Bufor miedzy odbiorem z gRPC a petla glowna, przy ~800 ramkach/s to kilka sekund zapasu.
	frameBuffer = 4096
	// Ile czasu przy zatrzymaniu dajemy na wyslanie zaleglych paczek.
	drainTimeout = 5 * time.Second
	// Przy dlugiej niedostepnosci brokera ostrzezenie o gubionych paczkach co tyle paczek.
	dropLogEvery = 120
)

type config struct {
	addr          string
	mqttHost      string
	mqttPort      int
	clientID      string
	topic         string
	sendInterval  time.Duration
	bufferBatches int
}

func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", "localhost:50051", "can-bridge gRPC address")
	flag.StringVar(&cfg.mqttHost, "mqtt-host", "localhost", "MQTT broker host")
	flag.IntVar(&cfg.mqttPort, "mqtt-port", 1883, "MQTT broker port")
	flag.StringVar(&cfg.clientID, "client-id", "perla-telemetry-uplink", "MQTT client ID")
	flag.StringVar(&cfg.topic, "topic", "telemetry/updates", "MQTT topic the batches are published on")
	flag.DurationVar(&cfg.sendInterval, "send-interval", 500*time.Millisecond, "how often received frames are sent as one batch")
	flag.IntVar(&cfg.bufferBatches, "buffer-batches", 60, "max batches kept while the broker is unreachable, oldest dropped first")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintln(os.Stderr, "invalid -log-level:", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := cfg.validate(); err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(2)
	}

	// Przy bledzie konczymy z kodem != 0, systemd podniesie usluge ponownie.
	if err := run(cfg); err != nil {
		slog.Error("telemetry-uplink stopped", "err", err)
		os.Exit(1)
	}
}

func (c config) validate() error {
	switch {
	case c.mqttHost == "":
		return errors.New("-mqtt-host must not be empty")
	case c.mqttPort < 1 || c.mqttPort > 65535:
		return errors.New("-mqtt-port must be in 1..65535")
	case c.clientID == "":
		return errors.New("-client-id must not be empty")
	case c.topic == "" || strings.ContainsAny(c.topic, "+#"):
		return errors.New("-topic must be non-empty and without wildcards (+, #)")
	case c.sendInterval <= 0:
		return errors.New("-send-interval must be > 0")
	case c.bufferBatches < 1:
		return errors.New("-buffer-batches must be >= 1")
	}
	return nil
}

func run(cfg config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	broker := fmt.Sprintf("tcp://%s:%d", cfg.mqttHost, cfg.mqttPort)
	client := newMQTTClient(broker, cfg.clientID)
	// ConnectRetry: Connect nie konczy sie bledem, tylko probuje w tle az broker wstanie
	client.Connect()
	defer client.Disconnect(250)

	queue := newBatchQueue(cfg.bufferBatches)
	pub := newPublisher(client, cfg.topic, queue)
	// Publisher ma wlasny kontekst, zeby po sygnale stopu mogl jeszcze wyslac zalegle paczki.
	pubCtx, pubCancel := context.WithCancel(context.Background())
	defer pubCancel()
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		pub.run(pubCtx)
	}()

	frames := make(chan *canGrpc.Frame, frameBuffer)
	clientErr := make(chan error, 1)
	go func() { clientErr <- subscribeForever(ctx, cfg.addr, frames) }()

	slog.Info("telemetry-uplink started", "addr", cfg.addr, "broker", broker, "topic", cfg.topic,
		"send_interval", cfg.sendInterval, "buffer_batches", cfg.bufferBatches)

	ticker := time.NewTicker(cfg.sendInterval)
	defer ticker.Stop()

	var pending []update
	flush := func() {
		if len(pending) == 0 {
			return // pusty interwal = brak publikacji
		}
		payload, err := json.Marshal(pending)
		if err != nil {
			// nie powinno sie zdarzyc, wartosci nieskonczone sa odfiltrowane w toUpdate
			slog.Error("encoding batch failed, batch dropped", "frames", len(pending), "err", err)
		} else if dropped := queue.push(payload, len(pending)); dropped > 0 {
			if dropped == 1 || dropped%dropLogEvery == 0 {
				slog.Warn("MQTT buffer full, dropping oldest batches", "dropped_total", dropped, "buffer_batches", cfg.bufferBatches)
			}
		}
		pending = pending[:0]
	}

	for {
		select {
		case f := <-frames:
			pending = append(pending, toUpdate(f, time.Now(), time.Local))
		case <-ticker.C:
			flush()
		case err := <-clientErr:
			if err != nil {
				return err
			}
			clientErr = nil
		case <-ctx.Done():
			slog.Info("shutting down")
			// ramki juz odebrane tez wysylamy
			for drained := false; !drained; {
				select {
				case f := <-frames:
					pending = append(pending, toUpdate(f, time.Now(), time.Local))
				default:
					drained = true
				}
			}
			flush()
			pub.drain()
			select {
			case <-pubDone:
			case <-time.After(drainTimeout):
				slog.Warn("could not send all batches before shutdown", "unsent", queue.len())
				pubCancel()
				<-pubDone
			}
			return nil
		}
	}
}
