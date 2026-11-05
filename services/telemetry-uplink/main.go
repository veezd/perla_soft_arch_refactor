// telemetry-uplink subskrybuje wszystkie ramki z can-bridge i co send-interval wysyla je
// jedna paczka przez lokalny broker MQTT (mosquitto) do pitstopu. Paczka zachowuje format
// JSON starego API WebSocket (tablica wiadomosci "update"), wiec telemetria w pitstopie
// dziala bez zmian.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/bridgeclient"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

const (
	// Bufor miedzy odbiorem z gRPC a petla glowna, przy ~800 ramkach/s to kilka sekund zapasu.
	frameBuffer = 4096
	// Ile czasu przy zatrzymaniu dajemy na wyslanie zaleglych paczek.
	drainTimeout = 5 * time.Second
	// Przy dlugiej niedostepnosci brokera ostrzezenie o gubionych paczkach co tyle paczek.
	dropLogEvery = 120
	// Ile czasu przy zatrzymaniu dajemy reporterowi na wyslanie STOPPING.
	reporterStopTimeout = 2 * time.Second
	// Po FAILED dajemy reporterowi chwile na wyslanie stanu, zanim proces sie zakonczy.
	failedFlushDelay = 300 * time.Millisecond
)

type config struct {
	addr          string
	healthAddr    string
	mqttHost      string
	mqttPort      int
	clientID      string
	topic         string
	sendInterval  time.Duration
	bufferBatches int
}

// defaultTopic to temat, z ktorego subskrybuje telegraf w pitstopie (ADR 0004).
const defaultTopic = "messages"

// parseFlags czyta flagi z args (bez nazwy programu), zwraca konfiguracje i poziom logow.
func parseFlags(args []string) (config, string, error) {
	var cfg config
	fs := flag.NewFlagSet("telemetry-uplink", flag.ContinueOnError)
	fs.StringVar(&cfg.addr, "addr", "localhost:50051", "can-bridge gRPC address")
	fs.StringVar(&cfg.healthAddr, "health-addr", status.DefaultAddr, "health-monitor gRPC address")
	fs.StringVar(&cfg.mqttHost, "mqtt-host", "localhost", "MQTT broker host")
	fs.IntVar(&cfg.mqttPort, "mqtt-port", 1883, "MQTT broker port")
	fs.StringVar(&cfg.clientID, "client-id", "perla-telemetry-uplink", "MQTT client ID")
	fs.StringVar(&cfg.topic, "topic", defaultTopic, "MQTT topic the batches are published on")
	fs.DurationVar(&cfg.sendInterval, "send-interval", 500*time.Millisecond, "how often received frames are sent as one batch")
	fs.IntVar(&cfg.bufferBatches, "buffer-batches", 60, "max batches kept while the broker is unreachable, oldest dropped first")
	logLevel := fs.String("log-level", "info", "debug|info|warn|error")
	err := fs.Parse(args)
	return cfg, *logLevel, err
}

func main() {
	cfg, logLevel, err := parseFlags(os.Args[1:])
	if err != nil {
		// FlagSet juz wypisal blad i uzycie; -h konczy sie kodem 0 jak w pakiecie flag
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	if err := logging.Setup(logLevel); err != nil {
		slog.Error("invalid -log-level", "err", err)
		os.Exit(2)
	}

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

	clk := clock.Real()
	rep := status.New("telemetry-uplink", "", status.Options{Addr: cfg.healthAddr, Clock: clk})
	repCtx, repCancel := context.WithCancel(context.Background())
	defer repCancel()
	go rep.Run(repCtx)

	if err := serve(ctx, cfg, clk, rep); err != nil {
		// Stop nadpisalby FAILED stanem STOPPING, wiec zamiast niego dajemy FAILED chwile na wyslanie.
		rep.SetState(healthGrpc.HealthState_HEALTH_STATE_FAILED, err.Error())
		time.Sleep(failedFlushDelay)
		return err
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), reporterStopTimeout)
	defer cancel()
	rep.Stop(stopCtx) // przed repCancel, zeby STOPPING doszlo do health-monitor
	return nil
}

func serve(ctx context.Context, cfg config, clk clock.Clock, rep *status.Reporter) error {
	broker := fmt.Sprintf("tcp://%s:%d", cfg.mqttHost, cfg.mqttPort)
	client := newMQTTClient(broker, cfg.clientID)
	// ConnectRetry: Connect nie konczy sie bledem, tylko probuje w tle az broker wstanie
	client.Connect()
	defer client.Disconnect(250)

	queue := newBatchQueue(cfg.bufferBatches)
	up := newUplink(queue, clk, rep, rep.SetState, client.IsConnectionOpen, frameBuffer)
	up.tick() // DEGRADED do czasu polaczenia z can-bridge i brokerem

	pub := newPublisher(client, cfg.topic, queue)
	pub.published = rep.Counter("batches_published")
	pub.acked = rep.Counter("batches_acked")
	// Publisher ma wlasny kontekst, zeby po sygnale stopu mogl jeszcze wyslac zalegle paczki.
	pubCtx, pubCancel := context.WithCancel(context.Background())
	defer pubCancel()
	pubDone := make(chan struct{})
	go func() {
		defer close(pubDone)
		pub.run(pubCtx)
	}()

	// klient MQTT istnieje, wiec usluga jest gotowa takze wtedy, gdy broker lub bridge jeszcze nie stoja
	sdnotify.Ready()
	go sdnotify.Watchdog(ctx, up.hb.Alive)

	// Add z pusta lista ID oznacza subskrypcje wszystkich ramek z obu zrodel.
	all := &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{}}}
	loopCtx, cancelLoop := context.WithCancel(ctx)
	defer cancelLoop()
	clientCtx, stopClient := context.WithCancel(ctx)
	defer stopClient()
	clientErr := make(chan error, 1)
	go func() {
		err := bridgeclient.Run(clientCtx, cfg.addr, all, up.handler(clientCtx),
			bridgeclient.Options{OnConnect: up.onConnect, OnDisconnect: up.onDisconnect})
		if err != nil {
			cancelLoop() // bridgeclient wraca z bledem tylko przy blednej konfiguracji (adres)
		}
		clientErr <- err
	}()

	slog.Info("telemetry-uplink started", "addr", cfg.addr, "broker", broker, "topic", cfg.topic,
		"send_interval", cfg.sendInterval, "buffer_batches", cfg.bufferBatches)

	up.loop(loopCtx, cfg.sendInterval)
	sdnotify.Stopping()
	// Klient konczy sie przed Stop reportera, zeby jego OnDisconnect nie nadpisal STOPPING.
	stopClient()
	err := <-clientErr

	pub.drain()
	select {
	case <-pubDone:
	case <-time.After(drainTimeout):
		slog.Warn("could not send all batches before shutdown", "unsent", queue.len())
		pubCancel()
		<-pubDone
	}
	return err
}
