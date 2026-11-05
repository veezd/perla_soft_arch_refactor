package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	dbcGen "github.com/Eko-Energia/Perla-main/services/can-bridge/internal/can-dbc-gen"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/logging"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/server"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

func main() {
	ifName := flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	addr := flag.String("addr", "localhost:50051", "gRPC listen address")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		slog.Error("invalid -log-level", "err", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(logging.New(level)))

	// Przy bledzie konczymy z kodem != 0, systemd (Restart=on-failure) podniesie usluge ponownie.
	if err := run(*ifName, *addr); err != nil {
		slog.Error("can-bridge stopped", "err", err)
		os.Exit(1)
	}
}

func run(ifName, addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bus, err := canbus.Open(ctx, ifName)
	if err != nil {
		return err
	}
	defer bus.Close()

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	frameCodec := codec.New(dbcGen.Messages().Database())
	bridge := server.NewServer(frameCodec, bus)
	grpcServer := grpc.NewServer()
	canGrpc.RegisterCanBridgeServiceServer(grpcServer, bridge)

	slog.Info("can-bridge started", "interface", ifName, "addr", lis.Addr().String())

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return bus.Receive(ctx, func(f can.Frame, receivedAt time.Time, receivedMonoNs int64, local bool) {
			if f.IsRemote {
				return // ramki RTR nie niosa sygnalow
			}
			decoded, err := frameCodec.Decode(f, receivedAt, receivedMonoNs)
			if err != nil {
				// ramki spoza DBC sa na magistrali normalne, nie zasmiecamy journala
				if !errors.Is(err, codec.ErrUnknownFrame) {
					slog.Warn("failed to decode frame", "frame", f.String(), "err", err)
				}
				return
			}
			source := canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
			if local {
				source = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
			}
			bridge.Publish(decoded, source)
		})
	})
	g.Go(func() error {
		return grpcServer.Serve(lis)
	})
	g.Go(func() error {
		<-ctx.Done()
		slog.Info("shutting down")
		bridge.Shutdown()
		grpcServer.GracefulStop()
		return nil
	})
	return g.Wait()
}
