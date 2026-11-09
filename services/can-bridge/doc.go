// Can-bridge odbiera surowe ramki z wybranego interfejsu can/vcan używając SocketCAN'a.
// Następnie formatuje je jako wiadomości Protobuf i hostując serwer gRPC udostępnia klientom z opcją subskrypcji konkretnych ramek.
//
// # Przykład użycia
//
//	can-bridge -i=vcan0 -addr=localhost:50051 -health-addr=localhost:50053 -log-level=info
//
// # Flags
//
//   - -i: Interfejs CAN z którego can-bridge będzie zczytywał ramki.
//   - -addr: Adres na którym can-bridge stawia server gRPC, na którym udostępnia wiadomości.
//   - -health-addr: Adres na którym działa usługa do której can-bridge ma zgłaszać swój stan funkcjonowania.
//   - -log-level: Najwyższy poziom powiadomień, które mają byc logowane przez usługe.
//
// # Environment
//
// ...
//
// # Signals and shutdown
//
// SIGINT and SIGTERM start a bounded graceful stop of the gRPC server.
//
// # Exit codes
//
//   - 0: clean stop
//   - 1: ...
package main
