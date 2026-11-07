// Package grpcserve to wspolne elementy serwerow gRPC uslug Perla: start i graceful stop
// serwera oraz Broker, czyli cache ostatniej wartosci z rozsylaniem do subskrybentow
// (strumienie Subscribe/Watch w vehicle-state i health-monitor).
package grpcserve

import (
	"context"
	"net"
	"time"

	"google.golang.org/grpc"
)

// shutdownGrace to czas na zakonczenie trwajacych wywolan po anulowaniu ctx. Strumienie
// Subscribe/Watch same sie nie koncza, wiec po tym czasie serwer jest zatrzymywany twardo.
var shutdownGrace = 3 * time.Second

// Serve uruchamia serwer gRPC na lis, z uslugami zarejestrowanymi przez register, i blokuje
// do anulowania ctx. Wtedy robi graceful stop (twardy Stop po shutdownGrace) i zwraca nil.
// Blad zwraca tylko wtedy, gdy serwer padl sam (np. zamkniety listener).
func Serve(ctx context.Context, lis net.Listener, register func(*grpc.Server)) error {
	srv := grpc.NewServer()
	register(srv)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(lis) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(shutdownGrace):
		srv.Stop()
		<-stopped
	}
	return <-errc
}
