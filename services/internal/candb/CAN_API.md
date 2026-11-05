# package candbgen

```go
import candbgen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
```

Pakiet candbgen koduje i dekoduje wiadomości CAN zdefiniowane w [can-db/CAN_DB.dbc](../../../can-db/CAN_DB.dbc).

Plik [gen/CAN_DB.dbc.go](gen/CAN_DB.dbc.go) generuje `cantool` z biblioteki [go.einride.tech/can](https://pkg.go.dev/go.einride.tech/can@v0.17.0) v0.17.0. Nie edytuj go ręcznie: po zmianie DBC uruchom [scripts/generate.sh](../../../scripts/generate.sh).

## Overview

Dla każdej wiadomości `BO_` z DBC generowany jest ten sam zestaw identyfikatorów. W tej dokumentacji `Msg` oznacza nazwę wiadomości (np. `Pedals_JTSN_WORKS`), `Signal` nazwę sygnału (np. `Steering`), a `T` typ surowej wartości sygnału. Lista wszystkich wiadomości z dokładnymi sygnaturami jest w [Katalogu wiadomości](#katalog-wiadomości).

| DBC | Go |
|---|---|
| `BO_ 65 Pedals_JTSN_WORKS` | `Pedals_JTSN_WORKS`, `NewPedals_JTSN_WORKS`, `Pedals_JTSN_WORKSReader`, `…Writer`, `…Descriptor` |
| `SG_ Steering` | `Steering`, `SetSteering`, a dla sygnałów fizycznych także `RawSteering`, `SetRawSteering` |
| `VAL_ 993 PRND 0 "P" …` | `Dashboard_Control_PRND` i stałe `Dashboard_Control_PRND_P`, … |
| `BU_: Pedals` | pole `Nodes().Pedals` |

Getter zawsze zaczyna się wielką literą, a setter dokleja `Set` bez zmiany wielkości liter: sygnał `headlights` daje `Headlights` i `Setheadlights`. Z nazw stałych usuwane są znaki niedozwolone w Go (`"MORE_HALF"` → `CoolingCabinManual_FanManual_MOREHALF`).

### Typy sygnałów

| Sygnał w DBC | `T` |
|---|---|
| ma tabelę wartości `VAL_` | [Msg_Signal](#type-msg_signal) |
| 1 bit | `bool` |
| do 8, 16, 32, 64 bitów | `uint8` … `uint64`, a dla sygnałów ze znakiem (`@1-`) `int8` … `int64` |

Sygnał jest *fizyczny*, gdy ma skalę różną od 1, offset różny od 0 albo zakres `[min|max]` węższy od zakresu bitowego. Wtedy [Signal](#func-msg-signal) i [SetSignal](#func-msg-setsignal) operują na `float64` (`raw × scale + offset`, przycięte do `[min, max]`), a wartość surową obsługują [RawSignal](#func-msg-rawsignal) i [SetRawSignal](#func-msg-setrawsignal). Pozostałe sygnały mają tylko `Signal` i `SetSignal` z typem `T`.

### Przepływ danych

```
          SetSignal(v)              Frame, MarshalFrame
 kod  ─────────────────►  *Msg  ──────────────────────────►  can.Frame
      ◄─────────────────        ◄──────────────────────────
          Signal()                  UnmarshalFrame,
                                    Messages().UnmarshalFrame
```

Każdy `*Msg` implementuje `can.FrameMarshaler`, `can.FrameUnmarshaler`, `can.Message` i [generated.Message](https://pkg.go.dev/go.einride.tech/can@v0.17.0/pkg/generated#Message), więc można go przekazać np. do `socketcan.Transmitter.TransmitMessage`.

### Czego pakiet nie generuje

- Kodu węzłów (`canrunner`, okresowe nadawanie), bo w DBC nie ma atrybutu `GenMsgSendType`. Okresowe nadawanie trzeba napisać samodzielnie, np. z `time.Ticker` i `Descriptor().CycleTime`.
- Wartości startowych (`GenSigStartValue`): [Reset](#func-msg-reset) zawsze zeruje.
- Synchronizacji: `*Msg` nie jest bezpieczny przy współbieżnym użyciu z wielu goroutine.
- Multipleksacji ani sygnałów IEEE float, bo DBC ich nie zawiera.

<details>
<summary>Example</summary>

```go
// Kodowanie: wiadomość → ramka
frame := candbgen.NewPedals_JTSN_WORKS().
	SetAccelPedal(42).
	SetSteering(-12.3).
	Frame()
fmt.Println(frame)

// Dekodowanie, gdy typ jest znany
var p candbgen.Pedals_JTSN_WORKS
if err := p.UnmarshalFrame(frame); err != nil {
	panic(err)
}
fmt.Println(p.AccelPedal(), p.Steering())

// Dekodowanie dowolnej ramki z busa
m, err := candbgen.Messages().UnmarshalFrame(frame)
if err != nil {
	panic(err)
}
fmt.Println(m)
```

Output:

```
041#00002A85FF
42 -12.3
{BrakesLinear: 0%, BrakesHall: 0%, AccelPedal: 42%, Steering: -12.3mm}
```

</details>

<details>
<summary>Example (GeneratedMessage)</summary>

```go
func logAny(m generated.Message) {
	d := m.Descriptor()
	fmt.Printf("[%s 0x%X od %s] %v\n", d.Name, d.ID, d.SenderNode, m)
}

// ...
logAny(candbgen.NewDashboard_Control())
logAny(candbgen.NewSafeState_Activ())
```

Output:

```
[Dashboard_Control 0x3E1 od Dashboard] {Absolute_Encoder: 540deg, PRND: P, Mode: Normal}
[SafeState_Activ 0x1 od Vector__XXX] {}
```

</details>

<details>
<summary>Example (SocketCAN)</summary>

```go
ctx := context.Background()
conn, err := socketcan.DialContext(ctx, "can", "vcan0")
if err != nil {
	log.Fatal(err)
}
defer conn.Close()

// Nadawanie: każdy *Msg jest can.Message
tx := socketcan.NewTransmitter(conn)
msg := candbgen.NewDashboard_Control().SetPRND(candbgen.Dashboard_Control_PRND_D)
if err := tx.TransmitMessage(ctx, msg); err != nil {
	log.Fatal(err)
}

// Podgląd ostatnich wartości: http://localhost:8080/can
var mu sync.Mutex
last := map[uint32]generated.Message{}
http.HandleFunc("/can", func(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	msgs := make([]generated.Message, 0, len(last))
	for _, m := range last {
		msgs = append(msgs, m)
	}
	candebug.ServeMessagesHTTP(w, r, msgs)
})
go func() { log.Println(http.ListenAndServe(":8080", nil)) }()

// Odbiór
rx := socketcan.NewReceiver(conn)
for rx.Receive() {
	m, err := candbgen.Messages().UnmarshalFrame(rx.Frame())
	if err != nil {
		continue // ramka spoza DBC albo z innym DLC
	}
	mu.Lock()
	last[m.Descriptor().ID] = m
	mu.Unlock()

	switch m := m.(type) {
	case *candbgen.Pedals_JTSN_WORKS:
		log.Printf("gaz: %.0f%%, skręt: %.1f mm", m.AccelPedal(), m.Steering())
	case *candbgen.BMSMaster_MasterVoltCurrTemp:
		log.Printf("pakiet: %.2f V", m.BMSMaster_MasterBatteryVoltage())
	default:
		log.Println(m.Descriptor().Name, m)
	}
}
if err := rx.Err(); err != nil {
	log.Fatal(err)
}
```

</details>

## Index

- [func Messages() \*MessagesDescriptor](#func-messages)
- [func Nodes() \*NodesDescriptor](#func-nodes)
- [type MessagesDescriptor](#type-messagesdescriptor)
  - [func (md \*MessagesDescriptor) Database() \*descriptor.Database](#func-messagesdescriptor-database)
  - [func (md \*MessagesDescriptor) UnmarshalFrame(f can.Frame) (generated.Message, error)](#func-messagesdescriptor-unmarshalframe)
- [type Msg](#type-msg)
  - [func NewMsg() \*Msg](#func-newmsg)
  - [func (m \*Msg) CopyFrom(o MsgReader) \*Msg](#func-msg-copyfrom)
  - [func (m \*Msg) Descriptor() \*descriptor.Message](#func-msg-descriptor)
  - [func (m \*Msg) Frame() can.Frame](#func-msg-frame)
  - [func (m \*Msg) MarshalFrame() (can.Frame, error)](#func-msg-marshalframe)
  - [func (m \*Msg) RawSignal() T](#func-msg-rawsignal)
  - [func (m \*Msg) Reset()](#func-msg-reset)
  - [func (m \*Msg) SetRawSignal(v T) \*Msg](#func-msg-setrawsignal)
  - [func (m \*Msg) SetSignal(v float64) \*Msg](#func-msg-setsignal)
  - [func (m \*Msg) Signal() float64](#func-msg-signal)
  - [func (m \*Msg) String() string](#func-msg-string)
  - [func (m \*Msg) UnmarshalFrame(f can.Frame) error](#func-msg-unmarshalframe)
- [type MsgDescriptor](#type-msgdescriptor)
- [type MsgReader](#type-msgreader)
- [type MsgWriter](#type-msgwriter)
- [type Msg_Signal](#type-msg_signal)
  - [func (v Msg_Signal) String() string](#func-msg_signal-string)
- [type NodesDescriptor](#type-nodesdescriptor)
- [Bugs](#bugs)

### Examples

- [Package](#overview)
- [Package (GeneratedMessage)](#overview)
- [Package (SocketCAN)](#overview)
- [Messages](#func-messages)
- [MessagesDescriptor.Database](#func-messagesdescriptor-database)
- [MessagesDescriptor.UnmarshalFrame](#func-messagesdescriptor-unmarshalframe)
- [NewMsg](#func-newmsg)
- [Msg.CopyFrom](#func-msg-copyfrom)
- [Msg.Descriptor](#func-msg-descriptor)
- [Msg.Frame](#func-msg-frame)
- [Msg.Reset](#func-msg-reset)
- [Msg.SetSignal (Chaining)](#func-msg-setsignal)
- [Msg.SetSignal (Physical)](#func-msg-setsignal)
- [Msg.Signal](#func-msg-signal)
- [Msg.String](#func-msg-string)
- [Msg.UnmarshalFrame](#func-msg-unmarshalframe)
- [MsgDescriptor](#type-msgdescriptor)
- [MsgReader](#type-msgreader)
- [MsgWriter](#type-msgwriter)
- [Msg_Signal](#type-msg_signal)
- [Msg_Signal (Bool)](#type-msg_signal)
- [Msg_Signal (Physical)](#type-msg_signal)

## Constants

Ta sekcja jest pusta. Stałe typów wyliczeniowych są opisane przy [type Msg_Signal](#type-msg_signal).

## Variables

Ta sekcja jest pusta.

## Functions

### func Messages

```go
func Messages() *MessagesDescriptor
```

Messages zwraca deskryptory wszystkich 117 wiadomości z DBC. Dane są wkompilowane w pakiet (plik `.dbc` nie jest potrzebny w runtime) i współdzielone globalnie, więc nie wolno ich modyfikować.

<details>
<summary>Example</summary>

```go
md := candbgen.Messages().Pedals_JTSN_WORKS
fmt.Println(md.Name, md.ID, md.Length, md.CycleTime)
```

Output:

```
Pedals_JTSN_WORKS 65 5 100ms
```

</details>

### func Nodes

```go
func Nodes() *NodesDescriptor
```

Nodes zwraca deskryptory 26 węzłów z sekcji `BU_`.

<details>
<summary>Example</summary>

```go
fmt.Println(candbgen.Nodes().Pedals.Name)
```

Output:

```
Pedals
```

</details>

## Types

### type MessagesDescriptor

```go
type MessagesDescriptor struct {
	Pedals_STATIC_EnginesNMT *Pedals_STATIC_EnginesNMTDescriptor
	SafeState_Activ          *SafeState_ActivDescriptor
	// ... jedno pole dla każdej wiadomości
}
```

MessagesDescriptor zawiera [MsgDescriptor](#type-msgdescriptor) każdej wiadomości w polu o jej nazwie.

#### func (\*MessagesDescriptor) Database

```go
func (md *MessagesDescriptor) Database() *descriptor.Database
```

Database zwraca całą bazę DBC jako [descriptor.Database](https://pkg.go.dev/go.einride.tech/can@v0.17.0/pkg/descriptor#Database). Pozwala w runtime wyszukać wiadomość, sygnał lub węzeł po ID i nazwie (`Message(id)`, `Signal(id, name)`, `Node(name)`) i odczytać sygnał bez znajomości wygenerowanego typu.

<details>
<summary>Example</summary>

```go
db := candbgen.Messages().Database()
fmt.Println(db.Name(), len(db.Messages), len(db.Nodes))

sig, _ := db.Signal(0x41, "Steering")
frame := candbgen.NewPedals_JTSN_WORKS().SetSteering(-12.3).Frame()
fmt.Println(sig.Name, sig.UnmarshalPhysical(frame.Data), sig.Unit)
```

Output:

```
CAN_DB 117 26
Steering -12.3 mm
```

</details>

#### func (\*MessagesDescriptor) UnmarshalFrame

```go
func (md *MessagesDescriptor) UnmarshalFrame(f can.Frame) (generated.Message, error)
```

UnmarshalFrame wybiera typ wiadomości na podstawie `f.ID`, dekoduje ramkę do nowej struktury i zwraca ją jako `generated.Message` (np. `*Pedals_JTSN_WORKS`). Konkretny typ można odczytać przez type switch. Zwraca błąd dla ID spoza DBC oraz w przypadkach opisanych przy [Msg.UnmarshalFrame](#func-msg-unmarshalframe).

Każde wywołanie alokuje nową strukturę, więc zwrócony wskaźnik można bezpiecznie przechowywać. Przy dużym ruchu taniej jest rozpoznać ID samodzielnie (`Messages().Msg.ID`) i dekodować do ponownie używanej struktury przez [Msg.UnmarshalFrame](#func-msg-unmarshalframe).

<details>
<summary>Example</summary>

```go
frames := []can.Frame{
	candbgen.NewDashboard_Control().SetPRND(candbgen.Dashboard_Control_PRND_D).Frame(),
	candbgen.NewPedals_JTSN_WORKS().SetAccelPedal(42).Frame(),
	{ID: 0x7FF, Length: 1},
}
for _, f := range frames {
	m, err := candbgen.Messages().UnmarshalFrame(f)
	if err != nil {
		fmt.Println("błąd:", err)
		continue
	}
	switch m := m.(type) {
	case *candbgen.Pedals_JTSN_WORKS:
		fmt.Println("gaz:", m.AccelPedal())
	case *candbgen.Dashboard_Control:
		fmt.Println("bieg:", m.PRND())
	}
}
```

Output:

```
bieg: D
gaz: 42
błąd: unmarshal CAN_DB frame: ID not in database: 2047
```

</details>

### type Msg

```go
type Msg struct {
	// zawiera prywatne pola z surowymi wartościami sygnałów
}
```

Msg reprezentuje jedną wiadomość z DBC. Każda z 117 wiadomości ma własny typ z poniższymi metodami. Pola są prywatne, dlatego wartości zawsze mieszczą się w zakresie bitowym sygnałów, a wiadomość zawsze da się zakodować. Wartość zerowa jest gotowa do użycia i równoważna `NewMsg()`.

Wiadomości bez sygnałów (`*_END`, `SafeState_Activ`, …) mają tylko metody niezwiązane z sygnałami i służą do wysłania lub rozpoznania samej ramki.

#### func NewMsg

```go
func NewMsg() *Msg
```

NewMsg zwraca wiadomość z wyzerowanymi surowymi wartościami sygnałów. Wartość `540deg` w przykładzie wynika z [błędu w DBC](#bugs).

<details>
<summary>Example</summary>

```go
fmt.Println(candbgen.NewDashboard_Control())
```

Output:

```
{Absolute_Encoder: 540deg, PRND: P, Mode: Normal}
```

</details>

#### func (\*Msg) CopyFrom

```go
func (m *Msg) CopyFrom(o MsgReader) *Msg
```

CopyFrom kopiuje wszystkie sygnały z `o` do `m` i zwraca `m`. Kopiuje przez `o.MarshalFrame` i `m.UnmarshalFrame`, a ich błędy ignoruje: jeśli `o` jest wadliwą implementacją [MsgReader](#type-msgreader), `m` pozostaje bez zmian.

<details>
<summary>Example</summary>

```go
live := candbgen.NewPedals_JTSN_WORKS().SetAccelPedal(42)
snapshot := candbgen.NewPedals_JTSN_WORKS().CopyFrom(live)
live.SetAccelPedal(0)
fmt.Println(snapshot.AccelPedal(), live.AccelPedal())
```

Output:

```
42 0
```

</details>

#### func (\*Msg) Descriptor

```go
func (m *Msg) Descriptor() *descriptor.Message
```

Descriptor zwraca metadane wiadomości z DBC: nazwę, ID, DLC, nadawcę (`"Vector__XXX"`, gdy go brak), cykl nadawania (0, gdy brak atrybutu `GenMsgCycleTime`) i sygnały. Jest równoważny `Messages().Msg.Message`.

<details>
<summary>Example</summary>

```go
d := candbgen.NewPedals_JTSN_WORKS().Descriptor()
fmt.Println(d.Name, d.ID, d.Length, d.SenderNode, d.CycleTime)
```

Output:

```
Pedals_JTSN_WORKS 65 5 Pedals 100ms
```

</details>

#### func (\*Msg) Frame

```go
func (m *Msg) Frame() can.Frame
```

Frame koduje wiadomość do ramki CAN: ustawia `ID`, `IsExtended` i `Length` według DBC i pakuje bity sygnałów zgodnie z ich kolejnością bajtów.

<details>
<summary>Example</summary>

```go
f := candbgen.NewCharger1_STATIC_OUT().SetCharger1OutputVoltage(400).Frame()
fmt.Printf("%#x %v %d\n", f.ID, f.IsExtended, f.Length)
fmt.Println(candbgen.NewPedals_END().Frame())
```

Output:

```
0x18ff50e5 true 8
05F#
```

</details>

#### func (\*Msg) MarshalFrame

```go
func (m *Msg) MarshalFrame() (can.Frame, error)
```

MarshalFrame działa jak [Frame](#func-msg-frame) i zawsze zwraca błąd `nil`. Istnieje, aby `*Msg` spełniał `can.FrameMarshaler`.

#### func (\*Msg) RawSignal

```go
func (m *Msg) RawSignal() T
```

RawSignal zwraca surową wartość sygnału fizycznego dokładnie tak, jak jest zapisana w ramce, bez skalowania i przycinania do `[min, max]`. Jest generowana tylko dla sygnałów fizycznych. Przykład jest przy [Signal](#func-msg-signal).

#### func (\*Msg) Reset

```go
func (m *Msg) Reset()
```

Reset zeruje surowe wartości wszystkich sygnałów (`0` lub `false`), co pozwala używać tej samej struktury ponownie bez alokacji. Przy niezerowym offsecie wartość fizyczna po Reset nie musi wynosić 0.

<details>
<summary>Example</summary>

```go
d := candbgen.NewDashboard_Control().SetPRND(candbgen.Dashboard_Control_PRND_D)
d.Reset()
fmt.Println(d.PRND())
```

Output:

```
P
```

</details>

#### func (\*Msg) SetRawSignal

```go
func (m *Msg) SetRawSignal(v T) *Msg
```

SetRawSignal ustawia surową wartość sygnału fizycznego i zwraca `m`. Wartość spoza zakresu bitowego jest saturowana. Przykład jest przy [SetSignal](#func-msg-setsignal).

#### func (\*Msg) SetSignal

```go
func (m *Msg) SetSignal(v float64) *Msg // sygnał fizyczny
func (m *Msg) SetSignal(v T) *Msg       // pozostałe sygnały
```

SetSignal ustawia sygnał i zwraca `m`, dzięki czemu wywołania można łączyć. Nigdy nie zwraca błędu: wartość fizyczna jest przycinana do `[min, max]`, a surowa saturowana do zakresu bitowego (`SetPRND(9)` zapisze `D`).

Dla sygnału fizycznego wynik `(v - offset) / scale` jest obcinany, a nie zaokrąglany, więc `SetAccVal_TrueVal(0.15)` zapisze raw 2 (0.10 g) zamiast 3. Gdy liczy się precyzja, policz wartość surową samodzielnie i użyj [SetRawSignal](#func-msg-setrawsignal).

<details>
<summary>Example (Chaining)</summary>

```go
msg := candbgen.NewSafeState_NODE().
	SetErrorCode(0x1234).
	SetNode_Execution_Halted(true)
fmt.Println(msg)
```

Output:

```
{ErrorCode: 4660, Reserved: 0, Severity: 0, Node_Execution_Halted: true, Error_Specific_Data: 0}
```

</details>

<details>
<summary>Example (Physical)</summary>

```go
a := candbgen.NewSafeState_AccVal()
for _, v := range []float64{10, 20, -1, 0.15} {
	a.SetAccVal_TrueVal(v)
	fmt.Println(v, "→", a.RawAccVal_TrueVal(), a.AccVal_TrueVal())
}

// Zaokrąglanie zamiast obcinania:
sig := candbgen.Messages().SafeState_AccVal.AccVal_TrueVal
a.SetRawAccVal_TrueVal(uint8(math.Round((0.15 - sig.Offset) / sig.Scale)))
fmt.Println(a.RawAccVal_TrueVal())
```

Output:

```
10 → 200 10
20 → 240 12
-1 → 0 0
0.15 → 2 0.1
3
```

</details>

#### func (\*Msg) Signal

```go
func (m *Msg) Signal() float64 // sygnał fizyczny
func (m *Msg) Signal() T       // pozostałe sygnały
```

Signal zwraca wartość sygnału. Dla sygnału fizycznego jest to `raw × scale + offset` przycięte do `[min, max]`, więc wartość spoza zakresu wysłana przez węzeł wygląda na skrajną. Prawdziwą wartość zwraca [RawSignal](#func-msg-rawsignal).

<details>
<summary>Example</summary>

```go
p := candbgen.NewPedals_JTSN_WORKS().SetSteering(-12.3)
fmt.Println(p.Steering(), p.RawSteering())

a := candbgen.NewSafeState_AccVal().SetRawAccVal_TrueVal(250) // poza [0, 12] g
fmt.Println(a.AccVal_TrueVal(), a.RawAccVal_TrueVal())
```

Output:

```
-12.3 -123
12 250
```

</details>

#### func (\*Msg) String

```go
func (m *Msg) String() string
```

String zwraca czytelną postać wiadomości: nazwy sygnałów, wartości fizyczne z jednostkami i nazwy wartości enumów.

<details>
<summary>Example</summary>

```go
fmt.Println(candbgen.NewPedals_JTSN_WORKS().SetAccelPedal(42).SetSteering(-12.3))
```

Output:

```
{BrakesLinear: 0%, BrakesHall: 0%, AccelPedal: 42%, Steering: -12.3mm}
```

</details>

#### func (\*Msg) UnmarshalFrame

```go
func (m *Msg) UnmarshalFrame(f can.Frame) error
```

UnmarshalFrame dekoduje ramkę do `m`. Zwraca błąd i pozostawia `m` bez zmian, gdy ramka ma inne ID, inną długość niż DLC z DBC, jest ramką RTR albo ma inny format ID (standardowy lub rozszerzony). Kontrola DLC jest ścisła: ramka krótsza lub dłuższa niż w DBC jest odrzucana.

<details>
<summary>Example</summary>

```go
var p candbgen.Pedals_JTSN_WORKS
bad := []can.Frame{
	candbgen.NewDashboard_Control().Frame(),
	{ID: 0x41, Length: 3},
	{ID: 0x41, Length: 5, IsRemote: true},
	{ID: 0x41, Length: 5, IsExtended: true},
}
for _, f := range bad {
	fmt.Println(p.UnmarshalFrame(f))
}
```

Output:

```
unmarshal Pedals_JTSN_WORKS: expects ID 65 (got 3E1#0000000000000000 with ID 993)
unmarshal Pedals_JTSN_WORKS: expects length 5 (got 041#000000 with length 3)
unmarshal Pedals_JTSN_WORKS: expects non-remote frame (got remote frame 041#R5)
unmarshal Pedals_JTSN_WORKS: expects standard ID (got 00000041#0000000000 with extended ID)
```

</details>

### type MsgDescriptor

```go
type MsgDescriptor struct {
	*descriptor.Message
	Signal *descriptor.Signal // jedno pole dla każdego sygnału
}
```

MsgDescriptor opisuje wiadomość i jej sygnały i jest dostępny jako `Messages().Msg`. Pola osadzonego [descriptor.Message](https://pkg.go.dev/go.einride.tech/can@v0.17.0/pkg/descriptor#Message) (`Name`, `ID`, `Length`, `CycleTime`, …) są dostępne bezpośrednio. [descriptor.Signal](https://pkg.go.dev/go.einride.tech/can@v0.17.0/pkg/descriptor#Signal) zawiera układ bitów (`Start`, `Length`, `IsBigEndian`, `IsSigned`), przeliczenie (`Scale`, `Offset`, `Min`, `Max`, `Unit`), komentarz `CM_` (`Description`) i tabelę `VAL_` (`ValueDescriptions`).

<details>
<summary>Example</summary>

```go
st := candbgen.Messages().Pedals_JTSN_WORKS.Steering
fmt.Println(st.Start, st.Length, st.IsSigned, st.IsBigEndian)
fmt.Println(st.Scale, st.Offset, st.Min, st.Max, st.Unit)
```

Output:

```
24 16 true false
0.1 0 -100 100 mm
```

</details>

### type MsgReader

```go
type MsgReader interface {
	can.FrameMarshaler
	Signal() float64 // T dla sygnałów niefizycznych
	RawSignal() T    // tylko sygnały fizyczne
	// ... dla każdego sygnału
}
```

MsgReader daje dostęp tylko do odczytu. Używaj go w parametrach funkcji, które nie modyfikują wiadomości, i do podstawiania własnych implementacji w testach.

<details>
<summary>Example</summary>

```go
func pedalSum(r candbgen.Pedals_JTSN_WORKSReader) float64 {
	return r.BrakesLinear() + r.AccelPedal()
}

// ...
fmt.Println(pedalSum(candbgen.NewPedals_JTSN_WORKS().SetAccelPedal(30).SetBrakesLinear(5)))
```

Output:

```
35
```

</details>

### type MsgWriter

```go
type MsgWriter interface {
	CopyFrom(MsgReader) *Msg
	SetSignal(float64) *Msg // T dla sygnałów niefizycznych
	SetRawSignal(T) *Msg    // tylko sygnały fizyczne
	// ... dla każdego sygnału
}
```

MsgWriter daje dostęp tylko do zapisu. Settery zwracają konkretny typ `*Msg`, a nie interfejs.

<details>
<summary>Example</summary>

```go
func setGear(w candbgen.Dashboard_ControlWriter, g candbgen.Dashboard_Control_PRND) {
	w.SetPRND(g)
}

// ...
d := candbgen.NewDashboard_Control()
setGear(d, candbgen.Dashboard_Control_PRND_R)
fmt.Println(d.PRND())
```

Output:

```
R
```

</details>

### type Msg_Signal

```go
type Msg_Signal uint8 // bool dla sygnałów 1-bitowych

const (
	Msg_Signal_Name Msg_Signal = value
	// ... dla każdej pozycji tabeli VAL_
)
```

Msg_Signal to typ wyliczeniowy sygnału, który ma w DBC tabelę `VAL_`. Wartości spoza tabeli są dozwolone (węzeł może wysłać wartość nieopisaną w DBC).

Gdy sygnał z tabelą jest jednocześnie fizyczny (`CoolingCabinManual.FanManual`, `RCD_STATIC_Charger{1,2,3}Comms.Control`), typu Msg_Signal używają [RawSignal](#func-msg-rawsignal) i [SetRawSignal](#func-msg-setrawsignal), a [Signal](#func-msg-signal) zwraca `float64`.

<details>
<summary>Example</summary>

```go
d := candbgen.NewDashboard_Control().SetPRND(candbgen.Dashboard_Control_PRND_D)
switch d.PRND() {
case candbgen.Dashboard_Control_PRND_D:
	fmt.Println("jazda do przodu")
case candbgen.Dashboard_Control_PRND_R:
	fmt.Println("wsteczny")
}
fmt.Println(d.PRND(), uint8(d.PRND()))
fmt.Println(candbgen.Dashboard_Control_PRND(9))
fmt.Println(d.SetPRND(9).PRND())
```

Output:

```
jazda do przodu
D 3
Dashboard_Control_PRND(9)
D
```

</details>

<details>
<summary>Example (Bool)</summary>

```go
l := candbgen.NewLightsFR_Status().Setheadlights(candbgen.LightsFR_Status_headlights_On)
fmt.Println(l.Headlights(), bool(l.Headlights()))
```

Output:

```
On true
```

</details>

<details>
<summary>Example (Physical)</summary>

```go
c := candbgen.NewCoolingCabinManual().SetRawFanManual(candbgen.CoolingCabinManual_FanManual_HALF)
fmt.Println(c.FanManual(), c.RawFanManual())
c.SetFanManual(55)
fmt.Println(c.FanManual(), c.RawFanManual())
fmt.Println(candbgen.CoolingCabinManual_FanManual_MOREHALF)
```

Output:

```
30 HALF
55 CoolingCabinManual_FanManual(55)
MORE_HALF
```

</details>

#### func (Msg_Signal) String

```go
func (v Msg_Signal) String() string
```

String zwraca opis wartości z DBC (np. `"MORE_HALF"`), a dla wartości spoza tabeli `Msg_Signal(n)`.

### type NodesDescriptor

```go
type NodesDescriptor struct {
	BMSMaster *descriptor.Node
	Charger1  *descriptor.Node
	// ... jedno pole dla każdego węzła
}
```

NodesDescriptor zawiera węzły z sekcji `BU_` jako [descriptor.Node](https://pkg.go.dev/go.einride.tech/can@v0.17.0/pkg/descriptor#Node) (`Name`, `Description`). Pakiet nie generuje dla węzłów żadnej logiki. Węzeł może wystąpić w linii `BU_:` tylko raz: duplikat tworzy zduplikowane pole i pakiet przestaje się kompilować.

## Bugs

- ☞ `Dashboard_Control.Absolute_Encoder` zawsze zwraca 540. DBC definiuje offset `+540` i zakres `[-540|540]`, więc najmniejsza możliwa wartość fizyczna to 540, a przycięcie do `max` daje 540 dla każdej wartości surowej. Offset powinien najpewniej wynosić `-540`. Do czasu poprawki używaj `RawAbsolute_Encoder`. Komentarz `CM_` tego sygnału opisuje „validity flag” i nie pasuje do sygnału.

  <details>
  <summary>Example</summary>

  ```go
  d := candbgen.NewDashboard_Control().SetRawAbsolute_Encoder(1000)
  fmt.Println(d.Absolute_Encoder(), d.RawAbsolute_Encoder())
  ```

  Output:

  ```
  540 1000
  ```

  </details>

- ☞ `SensorRL_Suspension` ma jednostkę `m/s`, a pozostałe `Sensor*_Suspension` mają `mm`.
- ☞ `SensorFL_END` ma ID `0x675`, a według wzorca pozostałych `*_END` powinno to być prawdopodobnie `0x67F`.
- ☞ Literówki z DBC przechodzą do API: `Erro_Code` (`SensorFL_NODE`, `SensorRR_NODE`), `Error_Sprecific_Data` (`RCD_STATIC_NODE`, `SensorRL_NODE`), `*MotorThrottleComand`, `Charger*StaringState`. Kod błędu w wiadomościach `*_NODE` nazywa się raz `Error_Code`, a raz `ErrorCode` (`SafeState_NODE`, `Cooling*_NODE`).

## Katalog wiadomości

Wiadomości w kolejności ID. Nagłówek podaje ID, format ID (`std` lub `ext`), DLC, nadawcę i cykl z DBC. Komentarz nad sygnałem podaje bity `start|długość` (`BE` oznacza big-endian), przeliczenie na wartość fizyczną, zakres i jednostkę (gdy różnią się od domyślnych) oraz pierwszą linię komentarza `CM_`. Pominięto metody wspólne dla wszystkich wiadomości (`Reset`, `CopyFrom`, `Descriptor`, `String`, `Frame`, `MarshalFrame`, `UnmarshalFrame`) i konstruktor `NewMsg`.

<details>
<summary><code>Pedals_STATIC_EnginesNMT</code> · 0x000 · std · DLC 2 · Pedals</summary>

```go
// NMT_Command: bity 0|8
// 0x01 - Go To Operational 0x02 - Go To Stopped 0x80 - Go To Pre-Operational 0x81 - Reset Node
func (m *Pedals_STATIC_EnginesNMT) NMT_Command() uint8
func (m *Pedals_STATIC_EnginesNMT) SetNMT_Command(v uint8) *Pedals_STATIC_EnginesNMT

// NodeID: bity 8|8
// Targed NodeID (if send zero, all CANOpen devices will react)
func (m *Pedals_STATIC_EnginesNMT) NodeID() uint8
func (m *Pedals_STATIC_EnginesNMT) SetNodeID(v uint8) *Pedals_STATIC_EnginesNMT
```

</details>

<details>
<summary><code>SafeState_Activ</code> · 0x001 · std · DLC 8</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SafeState_AccVal</code> · 0x002 · std · DLC 8 · SafeState · co 10s</summary>

```go
// AccVal_TrueVal: bity 0|8, fiz = raw×0.05+0, zakres [0, 12], g
// .05g/byte offset:0 e.g. 200, its corresponding 10g
func (m *SafeState_AccVal) AccVal_TrueVal() float64
func (m *SafeState_AccVal) SetAccVal_TrueVal(v float64) *SafeState_AccVal
func (m *SafeState_AccVal) RawAccVal_TrueVal() uint8
func (m *SafeState_AccVal) SetRawAccVal_TrueVal(v uint8) *SafeState_AccVal
```

</details>

<details>
<summary><code>SafeState_NODE</code> · 0x003 · std · DLC 8 · SafeState · co 5s</summary>

```go
// ErrorCode: bity 0|16
// Error Code
func (m *SafeState_NODE) ErrorCode() uint16
func (m *SafeState_NODE) SetErrorCode(v uint16) *SafeState_NODE

// Reserved: bity 16|4
func (m *SafeState_NODE) Reserved() uint8
func (m *SafeState_NODE) SetReserved(v uint8) *SafeState_NODE

// Severity: bity 20|3
func (m *SafeState_NODE) Severity() uint8
func (m *SafeState_NODE) SetSeverity(v uint8) *SafeState_NODE

// Node_Execution_Halted: bity 23|1
func (m *SafeState_NODE) Node_Execution_Halted() bool
func (m *SafeState_NODE) SetNode_Execution_Halted(v bool) *SafeState_NODE

// Error_Specific_Data: bity 24|40
func (m *SafeState_NODE) Error_Specific_Data() uint64
func (m *SafeState_NODE) SetError_Specific_Data(v uint64) *SafeState_NODE
```

</details>

<details>
<summary><code>CoolingCabinManual</code> · 0x00D · std · DLC 8</summary>

```go
// FanManual: bity 0|8, zakres [0, 100]
func (m *CoolingCabinManual) FanManual() float64
func (m *CoolingCabinManual) SetFanManual(v float64) *CoolingCabinManual
func (m *CoolingCabinManual) RawFanManual() CoolingCabinManual_FanManual
func (m *CoolingCabinManual) SetRawFanManual(v CoolingCabinManual_FanManual) *CoolingCabinManual
```

```go
type CoolingCabinManual_FanManual uint8

const (
	CoolingCabinManual_FanManual_OFF      CoolingCabinManual_FanManual = 0
	CoolingCabinManual_FanManual_HALF     CoolingCabinManual_FanManual = 30
	CoolingCabinManual_FanManual_MOREHALF CoolingCabinManual_FanManual = 70 // "MORE_HALF"
	CoolingCabinManual_FanManual_FULL     CoolingCabinManual_FanManual = 100
)
```

</details>

<details>
<summary><code>SafeState_SyncTick</code> · 0x01E · std · DLC 8 · SafeState · co 10s</summary>

```go
// SyncTick: bity 0|32, ms
func (m *SafeState_SyncTick) SyncTick() uint32
func (m *SafeState_SyncTick) SetSyncTick(v uint32) *SafeState_SyncTick
```

</details>

<details>
<summary><code>SafeState_END</code> · 0x01F · std · DLC 8 · SafeState</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>Pedals_NODE</code> · 0x040 · std · DLC 8 · Pedals · co 5s</summary>

```go
// Error_Code: bity 0|16
func (m *Pedals_NODE) Error_Code() uint16
func (m *Pedals_NODE) SetError_Code(v uint16) *Pedals_NODE

// Reserved: bity 16|4
func (m *Pedals_NODE) Reserved() uint8
func (m *Pedals_NODE) SetReserved(v uint8) *Pedals_NODE

// Severity: bity 20|3
func (m *Pedals_NODE) Severity() uint8
func (m *Pedals_NODE) SetSeverity(v uint8) *Pedals_NODE

// Node_Execution_Halted: bity 23|1
func (m *Pedals_NODE) Node_Execution_Halted() bool
func (m *Pedals_NODE) SetNode_Execution_Halted(v bool) *Pedals_NODE

// Error_Specific_Data: bity 24|40
func (m *Pedals_NODE) Error_Specific_Data() uint64
func (m *Pedals_NODE) SetError_Specific_Data(v uint64) *Pedals_NODE
```

</details>

<details>
<summary><code>Pedals_JTSN_WORKS</code> · 0x041 · std · DLC 5 · Pedals · co 100ms</summary>

```go
// BrakesLinear: bity 0|8, zakres [0, 100], %
// Brakes linear potentiometers (LPF 25mm) readout
func (m *Pedals_JTSN_WORKS) BrakesLinear() float64
func (m *Pedals_JTSN_WORKS) SetBrakesLinear(v float64) *Pedals_JTSN_WORKS
func (m *Pedals_JTSN_WORKS) RawBrakesLinear() uint8
func (m *Pedals_JTSN_WORKS) SetRawBrakesLinear(v uint8) *Pedals_JTSN_WORKS

// BrakesHall: bity 8|8, zakres [0, 100], %
// Brakes Hall readout
func (m *Pedals_JTSN_WORKS) BrakesHall() float64
func (m *Pedals_JTSN_WORKS) SetBrakesHall(v float64) *Pedals_JTSN_WORKS
func (m *Pedals_JTSN_WORKS) RawBrakesHall() uint8
func (m *Pedals_JTSN_WORKS) SetRawBrakesHall(v uint8) *Pedals_JTSN_WORKS

// AccelPedal: bity 16|8, zakres [0, 100], %
// Acceleration pedal readout
func (m *Pedals_JTSN_WORKS) AccelPedal() float64
func (m *Pedals_JTSN_WORKS) SetAccelPedal(v float64) *Pedals_JTSN_WORKS
func (m *Pedals_JTSN_WORKS) RawAccelPedal() uint8
func (m *Pedals_JTSN_WORKS) SetRawAccelPedal(v uint8) *Pedals_JTSN_WORKS

// Steering: bity 24|16, fiz = raw×0.1+0, zakres [-100, 100], mm
// Wychylenie maglownicy
func (m *Pedals_JTSN_WORKS) Steering() float64
func (m *Pedals_JTSN_WORKS) SetSteering(v float64) *Pedals_JTSN_WORKS
func (m *Pedals_JTSN_WORKS) RawSteering() int16
func (m *Pedals_JTSN_WORKS) SetRawSteering(v int16) *Pedals_JTSN_WORKS
```

</details>

<details>
<summary><code>Pedals_END</code> · 0x05F · std · DLC 0 · Pedals</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>BMSMaster_NODE</code> · 0x080 · std · DLC 8 · BMSMaster · co 5s</summary>

```go
// Error_Code: bity 0|16
// Error code from csv errors file
func (m *BMSMaster_NODE) Error_Code() uint16
func (m *BMSMaster_NODE) SetError_Code(v uint16) *BMSMaster_NODE

// Reserved: bity 16|4
// Reserved for future use
func (m *BMSMaster_NODE) Reserved() uint8
func (m *BMSMaster_NODE) SetReserved(v uint8) *BMSMaster_NODE

// Severity: bity 20|3
func (m *BMSMaster_NODE) Severity() uint8
func (m *BMSMaster_NODE) SetSeverity(v uint8) *BMSMaster_NODE

// Node_Execution_Halted: bity 23|1
func (m *BMSMaster_NODE) Node_Execution_Halted() bool
func (m *BMSMaster_NODE) SetNode_Execution_Halted(v bool) *BMSMaster_NODE

// Error_Specific_Data: bity 24|40
// Blob for error specific data (sensor reading, variable dump, etc. - depeneds of error)
func (m *BMSMaster_NODE) Error_Specific_Data() uint64
func (m *BMSMaster_NODE) SetError_Specific_Data(v uint64) *BMSMaster_NODE
```

</details>

<details>
<summary><code>BMSMaster_MasterVoltCurrTemp</code> · 0x082 · std · DLC 6 · BMSMaster · co 500ms</summary>

```go
// BMSMaster_MasterBatteryVoltage: bity 0|16, fiz = raw×0.1+0, zakres [63, 87], V
// Master battery Voltage MSB value which is read by ADC embedded in stm32 core on BMS Master board
func (m *BMSMaster_MasterVoltCurrTemp) BMSMaster_MasterBatteryVoltage() float64
func (m *BMSMaster_MasterVoltCurrTemp) SetBMSMaster_MasterBatteryVoltage(v float64) *BMSMaster_MasterVoltCurrTemp
func (m *BMSMaster_MasterVoltCurrTemp) RawBMSMaster_MasterBatteryVoltage() uint16
func (m *BMSMaster_MasterVoltCurrTemp) SetRawBMSMaster_MasterBatteryVoltage(v uint16) *BMSMaster_MasterVoltCurrTemp

// BMSMaster_MasterBatteryCurrent: bity 16|16, fiz = raw×0.1+0, zakres [-350, 350], A
// Master battery Current LSB value which is read by ADC embedded in stm32 core on BMS Master board. SIGN CONVENTION: positive = charging, negative = discharging - the JK's own convention, so the two current sources compare directly.
func (m *BMSMaster_MasterVoltCurrTemp) BMSMaster_MasterBatteryCurrent() float64
func (m *BMSMaster_MasterVoltCurrTemp) SetBMSMaster_MasterBatteryCurrent(v float64) *BMSMaster_MasterVoltCurrTemp
func (m *BMSMaster_MasterVoltCurrTemp) RawBMSMaster_MasterBatteryCurrent() int16
func (m *BMSMaster_MasterVoltCurrTemp) SetRawBMSMaster_MasterBatteryCurrent(v int16) *BMSMaster_MasterVoltCurrTemp

// BMSMaster_MasterBatteryTemperature: bity 32|16, fiz = raw×0.01+0, zakres [0, 100], C
// Master battery Temperature MSB value which is read by ADC embedded in stm32 core on BMS Master board
func (m *BMSMaster_MasterVoltCurrTemp) BMSMaster_MasterBatteryTemperature() float64
func (m *BMSMaster_MasterVoltCurrTemp) SetBMSMaster_MasterBatteryTemperature(v float64) *BMSMaster_MasterVoltCurrTemp
func (m *BMSMaster_MasterVoltCurrTemp) RawBMSMaster_MasterBatteryTemperature() uint16
func (m *BMSMaster_MasterVoltCurrTemp) SetRawBMSMaster_MasterBatteryTemperature(v uint16) *BMSMaster_MasterVoltCurrTemp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm1Temp</code> · 0x083 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm1Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB1Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB1Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB1Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB1Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB2Therm1Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB2Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB2Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB2Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB2Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB3Therm1Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB3Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB3Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB3Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB3Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB4Therm1Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB4Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB4Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB4Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB4Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB5Therm1Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB5Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB5Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB5Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB5Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB6Therm1Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB6Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB6Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB6Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB6Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp

// BMSMaster_PCB7Therm1Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm1Temp) BMSMaster_PCB7Therm1Temp() float64
func (m *BMSMaster_PCBsTherm1Temp) SetBMSMaster_PCB7Therm1Temp(v float64) *BMSMaster_PCBsTherm1Temp
func (m *BMSMaster_PCBsTherm1Temp) RawBMSMaster_PCB7Therm1Temp() uint8
func (m *BMSMaster_PCBsTherm1Temp) SetRawBMSMaster_PCB7Therm1Temp(v uint8) *BMSMaster_PCBsTherm1Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm2Temp</code> · 0x084 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm2Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB1Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB1Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB1Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB1Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB2Therm2Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB2Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB2Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB2Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB2Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB3Therm2Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB3Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB3Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB3Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB3Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB4Therm2Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB4Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB4Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB4Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB4Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB5Therm2Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB5Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB5Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB5Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB5Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB6Therm2Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB6Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB6Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB6Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB6Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp

// BMSMaster_PCB7Therm2Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm2Temp) BMSMaster_PCB7Therm2Temp() float64
func (m *BMSMaster_PCBsTherm2Temp) SetBMSMaster_PCB7Therm2Temp(v float64) *BMSMaster_PCBsTherm2Temp
func (m *BMSMaster_PCBsTherm2Temp) RawBMSMaster_PCB7Therm2Temp() uint8
func (m *BMSMaster_PCBsTherm2Temp) SetRawBMSMaster_PCB7Therm2Temp(v uint8) *BMSMaster_PCBsTherm2Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm3Temp</code> · 0x085 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm3Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB1Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB1Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB1Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB1Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB2Therm3Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB2Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB2Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB2Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB2Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB3Therm3Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB3Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB3Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB3Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB3Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB4Therm3Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB4Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB4Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB4Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB4Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB5Therm3Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB5Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB5Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB5Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB5Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB6Therm3Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB6Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB6Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB6Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB6Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp

// BMSMaster_PCB7Therm3Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm3Temp) BMSMaster_PCB7Therm3Temp() float64
func (m *BMSMaster_PCBsTherm3Temp) SetBMSMaster_PCB7Therm3Temp(v float64) *BMSMaster_PCBsTherm3Temp
func (m *BMSMaster_PCBsTherm3Temp) RawBMSMaster_PCB7Therm3Temp() uint8
func (m *BMSMaster_PCBsTherm3Temp) SetRawBMSMaster_PCB7Therm3Temp(v uint8) *BMSMaster_PCBsTherm3Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm4Temp</code> · 0x086 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm4Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB1Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB1Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB1Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB1Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB2Therm4Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB2Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB2Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB2Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB2Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB3Therm4Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB3Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB3Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB3Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB3Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB4Therm4Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB4Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB4Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB4Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB4Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB5Therm4Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB5Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB5Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB5Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB5Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB6Therm4Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB6Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB6Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB6Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB6Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp

// BMSMaster_PCB7Therm4Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm4Temp) BMSMaster_PCB7Therm4Temp() float64
func (m *BMSMaster_PCBsTherm4Temp) SetBMSMaster_PCB7Therm4Temp(v float64) *BMSMaster_PCBsTherm4Temp
func (m *BMSMaster_PCBsTherm4Temp) RawBMSMaster_PCB7Therm4Temp() uint8
func (m *BMSMaster_PCBsTherm4Temp) SetRawBMSMaster_PCB7Therm4Temp(v uint8) *BMSMaster_PCBsTherm4Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm5Temp</code> · 0x087 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm5Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB1Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB1Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB1Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB1Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB2Therm5Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB2Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB2Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB2Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB2Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB3Therm5Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB3Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB3Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB3Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB3Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB4Therm5Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB4Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB4Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB4Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB4Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB5Therm5Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB5Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB5Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB5Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB5Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB6Therm5Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB6Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB6Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB6Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB6Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp

// BMSMaster_PCB7Therm5Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm5Temp) BMSMaster_PCB7Therm5Temp() float64
func (m *BMSMaster_PCBsTherm5Temp) SetBMSMaster_PCB7Therm5Temp(v float64) *BMSMaster_PCBsTherm5Temp
func (m *BMSMaster_PCBsTherm5Temp) RawBMSMaster_PCB7Therm5Temp() uint8
func (m *BMSMaster_PCBsTherm5Temp) SetRawBMSMaster_PCB7Therm5Temp(v uint8) *BMSMaster_PCBsTherm5Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm6Temp</code> · 0x088 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm6Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB1Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB1Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB1Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB1Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB2Therm6Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB2Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB2Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB2Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB2Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB3Therm6Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB3Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB3Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB3Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB3Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB4Therm6Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB4Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB4Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB4Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB4Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB5Therm6Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB5Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB5Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB5Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB5Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB6Therm6Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB6Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB6Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB6Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB6Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp

// BMSMaster_PCB7Therm6Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm6Temp) BMSMaster_PCB7Therm6Temp() float64
func (m *BMSMaster_PCBsTherm6Temp) SetBMSMaster_PCB7Therm6Temp(v float64) *BMSMaster_PCBsTherm6Temp
func (m *BMSMaster_PCBsTherm6Temp) RawBMSMaster_PCB7Therm6Temp() uint8
func (m *BMSMaster_PCBsTherm6Temp) SetRawBMSMaster_PCB7Therm6Temp(v uint8) *BMSMaster_PCBsTherm6Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm7Temp</code> · 0x089 · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm7Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB1Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB1Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB1Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB1Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB2Therm7Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB2Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB2Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB2Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB2Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB3Therm7Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB3Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB3Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB3Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB3Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB4Therm7Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB4Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB4Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB4Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB4Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB5Therm7Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB5Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB5Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB5Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB5Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB6Therm7Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB6Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB6Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB6Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB6Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp

// BMSMaster_PCB7Therm7Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm7Temp) BMSMaster_PCB7Therm7Temp() float64
func (m *BMSMaster_PCBsTherm7Temp) SetBMSMaster_PCB7Therm7Temp(v float64) *BMSMaster_PCBsTherm7Temp
func (m *BMSMaster_PCBsTherm7Temp) RawBMSMaster_PCB7Therm7Temp() uint8
func (m *BMSMaster_PCBsTherm7Temp) SetRawBMSMaster_PCB7Therm7Temp(v uint8) *BMSMaster_PCBsTherm7Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm8Temp</code> · 0x08A · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm8Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB1Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB1Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB1Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB1Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB2Therm8Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB2Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB2Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB2Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB2Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB3Therm8Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB3Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB3Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB3Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB3Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB4Therm8Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB4Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB4Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB4Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB4Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB5Therm8Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB5Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB5Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB5Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB5Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB6Therm8Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB6Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB6Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB6Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB6Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp

// BMSMaster_PCB7Therm8Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm8Temp) BMSMaster_PCB7Therm8Temp() float64
func (m *BMSMaster_PCBsTherm8Temp) SetBMSMaster_PCB7Therm8Temp(v float64) *BMSMaster_PCBsTherm8Temp
func (m *BMSMaster_PCBsTherm8Temp) RawBMSMaster_PCB7Therm8Temp() uint8
func (m *BMSMaster_PCBsTherm8Temp) SetRawBMSMaster_PCB7Therm8Temp(v uint8) *BMSMaster_PCBsTherm8Temp
```

</details>

<details>
<summary><code>BMSMaster_PCBsTherm9Temp</code> · 0x08B · std · DLC 7 · BMSMaster · co 1s</summary>

```go
// BMSMaster_PCB1Therm9Temp: bity 0|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB1Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB1Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB1Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB1Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB2Therm9Temp: bity 8|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB2Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB2Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB2Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB2Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB3Therm9Temp: bity 16|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB3Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB3Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB3Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB3Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB4Therm9Temp: bity 24|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB4Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB4Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB4Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB4Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB5Therm9Temp: bity 32|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB5Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB5Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB5Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB5Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB6Therm9Temp: bity 40|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB6Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB6Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB6Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB6Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp

// BMSMaster_PCB7Therm9Temp: bity 48|8, fiz = raw×0.39216+0, zakres [0, 100], C
func (m *BMSMaster_PCBsTherm9Temp) BMSMaster_PCB7Therm9Temp() float64
func (m *BMSMaster_PCBsTherm9Temp) SetBMSMaster_PCB7Therm9Temp(v float64) *BMSMaster_PCBsTherm9Temp
func (m *BMSMaster_PCBsTherm9Temp) RawBMSMaster_PCB7Therm9Temp() uint8
func (m *BMSMaster_PCBsTherm9Temp) SetRawBMSMaster_PCB7Therm9Temp(v uint8) *BMSMaster_PCBsTherm9Temp
```

</details>

<details>
<summary><code>BMSMaster_JK_Pack</code> · 0x08C · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_PackVoltage: bity 0|16, fiz = raw×0.01+0, zakres [0, 100], V
func (m *BMSMaster_JK_Pack) BMSMaster_JK_PackVoltage() float64
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_PackVoltage(v float64) *BMSMaster_JK_Pack
func (m *BMSMaster_JK_Pack) RawBMSMaster_JK_PackVoltage() uint16
func (m *BMSMaster_JK_Pack) SetRawBMSMaster_JK_PackVoltage(v uint16) *BMSMaster_JK_Pack

// BMSMaster_JK_PackCurrent: bity 16|16, fiz = raw×0.1+0, zakres [-350, 350], A
// Pack current as reported by the JK BMS internal shunt. SIGN CONVENTION: positive = charging, negative = discharging - the JK protocol's own sign, passed through unaltered, and the same as BMSMaster_MasterBatteryCurrent.
func (m *BMSMaster_JK_Pack) BMSMaster_JK_PackCurrent() float64
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_PackCurrent(v float64) *BMSMaster_JK_Pack
func (m *BMSMaster_JK_Pack) RawBMSMaster_JK_PackCurrent() int16
func (m *BMSMaster_JK_Pack) SetRawBMSMaster_JK_PackCurrent(v int16) *BMSMaster_JK_Pack

// BMSMaster_JK_SOC: bity 32|8, zakres [0, 100], %
func (m *BMSMaster_JK_Pack) BMSMaster_JK_SOC() float64
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_SOC(v float64) *BMSMaster_JK_Pack
func (m *BMSMaster_JK_Pack) RawBMSMaster_JK_SOC() uint8
func (m *BMSMaster_JK_Pack) SetRawBMSMaster_JK_SOC(v uint8) *BMSMaster_JK_Pack

// BMSMaster_JK_SOH: bity 40|8, zakres [0, 100], %
func (m *BMSMaster_JK_Pack) BMSMaster_JK_SOH() float64
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_SOH(v float64) *BMSMaster_JK_Pack
func (m *BMSMaster_JK_Pack) RawBMSMaster_JK_SOH() uint8
func (m *BMSMaster_JK_Pack) SetRawBMSMaster_JK_SOH(v uint8) *BMSMaster_JK_Pack

// BMSMaster_JK_StatusFlags: bity 48|8
func (m *BMSMaster_JK_Pack) BMSMaster_JK_StatusFlags() uint8
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_StatusFlags(v uint8) *BMSMaster_JK_Pack

// BMSMaster_JK_ModeFlags: bity 56|8
func (m *BMSMaster_JK_Pack) BMSMaster_JK_ModeFlags() uint8
func (m *BMSMaster_JK_Pack) SetBMSMaster_JK_ModeFlags(v uint8) *BMSMaster_JK_Pack
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_1_4</code> · 0x08D · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell1_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_1_4) BMSMaster_JK_Cell1_mV() float64
func (m *BMSMaster_JK_Cells_1_4) SetBMSMaster_JK_Cell1_mV(v float64) *BMSMaster_JK_Cells_1_4
func (m *BMSMaster_JK_Cells_1_4) RawBMSMaster_JK_Cell1_mV() uint16
func (m *BMSMaster_JK_Cells_1_4) SetRawBMSMaster_JK_Cell1_mV(v uint16) *BMSMaster_JK_Cells_1_4

// BMSMaster_JK_Cell2_mV: bity 16|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_1_4) BMSMaster_JK_Cell2_mV() float64
func (m *BMSMaster_JK_Cells_1_4) SetBMSMaster_JK_Cell2_mV(v float64) *BMSMaster_JK_Cells_1_4
func (m *BMSMaster_JK_Cells_1_4) RawBMSMaster_JK_Cell2_mV() uint16
func (m *BMSMaster_JK_Cells_1_4) SetRawBMSMaster_JK_Cell2_mV(v uint16) *BMSMaster_JK_Cells_1_4

// BMSMaster_JK_Cell3_mV: bity 32|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_1_4) BMSMaster_JK_Cell3_mV() float64
func (m *BMSMaster_JK_Cells_1_4) SetBMSMaster_JK_Cell3_mV(v float64) *BMSMaster_JK_Cells_1_4
func (m *BMSMaster_JK_Cells_1_4) RawBMSMaster_JK_Cell3_mV() uint16
func (m *BMSMaster_JK_Cells_1_4) SetRawBMSMaster_JK_Cell3_mV(v uint16) *BMSMaster_JK_Cells_1_4

// BMSMaster_JK_Cell4_mV: bity 48|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_1_4) BMSMaster_JK_Cell4_mV() float64
func (m *BMSMaster_JK_Cells_1_4) SetBMSMaster_JK_Cell4_mV(v float64) *BMSMaster_JK_Cells_1_4
func (m *BMSMaster_JK_Cells_1_4) RawBMSMaster_JK_Cell4_mV() uint16
func (m *BMSMaster_JK_Cells_1_4) SetRawBMSMaster_JK_Cell4_mV(v uint16) *BMSMaster_JK_Cells_1_4
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_5_8</code> · 0x08E · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell5_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_5_8) BMSMaster_JK_Cell5_mV() float64
func (m *BMSMaster_JK_Cells_5_8) SetBMSMaster_JK_Cell5_mV(v float64) *BMSMaster_JK_Cells_5_8
func (m *BMSMaster_JK_Cells_5_8) RawBMSMaster_JK_Cell5_mV() uint16
func (m *BMSMaster_JK_Cells_5_8) SetRawBMSMaster_JK_Cell5_mV(v uint16) *BMSMaster_JK_Cells_5_8

// BMSMaster_JK_Cell6_mV: bity 16|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_5_8) BMSMaster_JK_Cell6_mV() float64
func (m *BMSMaster_JK_Cells_5_8) SetBMSMaster_JK_Cell6_mV(v float64) *BMSMaster_JK_Cells_5_8
func (m *BMSMaster_JK_Cells_5_8) RawBMSMaster_JK_Cell6_mV() uint16
func (m *BMSMaster_JK_Cells_5_8) SetRawBMSMaster_JK_Cell6_mV(v uint16) *BMSMaster_JK_Cells_5_8

// BMSMaster_JK_Cell7_mV: bity 32|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_5_8) BMSMaster_JK_Cell7_mV() float64
func (m *BMSMaster_JK_Cells_5_8) SetBMSMaster_JK_Cell7_mV(v float64) *BMSMaster_JK_Cells_5_8
func (m *BMSMaster_JK_Cells_5_8) RawBMSMaster_JK_Cell7_mV() uint16
func (m *BMSMaster_JK_Cells_5_8) SetRawBMSMaster_JK_Cell7_mV(v uint16) *BMSMaster_JK_Cells_5_8

// BMSMaster_JK_Cell8_mV: bity 48|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_5_8) BMSMaster_JK_Cell8_mV() float64
func (m *BMSMaster_JK_Cells_5_8) SetBMSMaster_JK_Cell8_mV(v float64) *BMSMaster_JK_Cells_5_8
func (m *BMSMaster_JK_Cells_5_8) RawBMSMaster_JK_Cell8_mV() uint16
func (m *BMSMaster_JK_Cells_5_8) SetRawBMSMaster_JK_Cell8_mV(v uint16) *BMSMaster_JK_Cells_5_8
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_9_12</code> · 0x08F · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell9_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_9_12) BMSMaster_JK_Cell9_mV() float64
func (m *BMSMaster_JK_Cells_9_12) SetBMSMaster_JK_Cell9_mV(v float64) *BMSMaster_JK_Cells_9_12
func (m *BMSMaster_JK_Cells_9_12) RawBMSMaster_JK_Cell9_mV() uint16
func (m *BMSMaster_JK_Cells_9_12) SetRawBMSMaster_JK_Cell9_mV(v uint16) *BMSMaster_JK_Cells_9_12

// BMSMaster_JK_Cell10_mV: bity 16|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_9_12) BMSMaster_JK_Cell10_mV() float64
func (m *BMSMaster_JK_Cells_9_12) SetBMSMaster_JK_Cell10_mV(v float64) *BMSMaster_JK_Cells_9_12
func (m *BMSMaster_JK_Cells_9_12) RawBMSMaster_JK_Cell10_mV() uint16
func (m *BMSMaster_JK_Cells_9_12) SetRawBMSMaster_JK_Cell10_mV(v uint16) *BMSMaster_JK_Cells_9_12

// BMSMaster_JK_Cell11_mV: bity 32|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_9_12) BMSMaster_JK_Cell11_mV() float64
func (m *BMSMaster_JK_Cells_9_12) SetBMSMaster_JK_Cell11_mV(v float64) *BMSMaster_JK_Cells_9_12
func (m *BMSMaster_JK_Cells_9_12) RawBMSMaster_JK_Cell11_mV() uint16
func (m *BMSMaster_JK_Cells_9_12) SetRawBMSMaster_JK_Cell11_mV(v uint16) *BMSMaster_JK_Cells_9_12

// BMSMaster_JK_Cell12_mV: bity 48|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_9_12) BMSMaster_JK_Cell12_mV() float64
func (m *BMSMaster_JK_Cells_9_12) SetBMSMaster_JK_Cell12_mV(v float64) *BMSMaster_JK_Cells_9_12
func (m *BMSMaster_JK_Cells_9_12) RawBMSMaster_JK_Cell12_mV() uint16
func (m *BMSMaster_JK_Cells_9_12) SetRawBMSMaster_JK_Cell12_mV(v uint16) *BMSMaster_JK_Cells_9_12
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_13_16</code> · 0x090 · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell13_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_13_16) BMSMaster_JK_Cell13_mV() float64
func (m *BMSMaster_JK_Cells_13_16) SetBMSMaster_JK_Cell13_mV(v float64) *BMSMaster_JK_Cells_13_16
func (m *BMSMaster_JK_Cells_13_16) RawBMSMaster_JK_Cell13_mV() uint16
func (m *BMSMaster_JK_Cells_13_16) SetRawBMSMaster_JK_Cell13_mV(v uint16) *BMSMaster_JK_Cells_13_16

// BMSMaster_JK_Cell14_mV: bity 16|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_13_16) BMSMaster_JK_Cell14_mV() float64
func (m *BMSMaster_JK_Cells_13_16) SetBMSMaster_JK_Cell14_mV(v float64) *BMSMaster_JK_Cells_13_16
func (m *BMSMaster_JK_Cells_13_16) RawBMSMaster_JK_Cell14_mV() uint16
func (m *BMSMaster_JK_Cells_13_16) SetRawBMSMaster_JK_Cell14_mV(v uint16) *BMSMaster_JK_Cells_13_16

// BMSMaster_JK_Cell15_mV: bity 32|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_13_16) BMSMaster_JK_Cell15_mV() float64
func (m *BMSMaster_JK_Cells_13_16) SetBMSMaster_JK_Cell15_mV(v float64) *BMSMaster_JK_Cells_13_16
func (m *BMSMaster_JK_Cells_13_16) RawBMSMaster_JK_Cell15_mV() uint16
func (m *BMSMaster_JK_Cells_13_16) SetRawBMSMaster_JK_Cell15_mV(v uint16) *BMSMaster_JK_Cells_13_16

// BMSMaster_JK_Cell16_mV: bity 48|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_13_16) BMSMaster_JK_Cell16_mV() float64
func (m *BMSMaster_JK_Cells_13_16) SetBMSMaster_JK_Cell16_mV(v float64) *BMSMaster_JK_Cells_13_16
func (m *BMSMaster_JK_Cells_13_16) RawBMSMaster_JK_Cell16_mV() uint16
func (m *BMSMaster_JK_Cells_13_16) SetRawBMSMaster_JK_Cell16_mV(v uint16) *BMSMaster_JK_Cells_13_16
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_17_20</code> · 0x091 · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell17_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_17_20) BMSMaster_JK_Cell17_mV() float64
func (m *BMSMaster_JK_Cells_17_20) SetBMSMaster_JK_Cell17_mV(v float64) *BMSMaster_JK_Cells_17_20
func (m *BMSMaster_JK_Cells_17_20) RawBMSMaster_JK_Cell17_mV() uint16
func (m *BMSMaster_JK_Cells_17_20) SetRawBMSMaster_JK_Cell17_mV(v uint16) *BMSMaster_JK_Cells_17_20

// BMSMaster_JK_Cell18_mV: bity 16|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_17_20) BMSMaster_JK_Cell18_mV() float64
func (m *BMSMaster_JK_Cells_17_20) SetBMSMaster_JK_Cell18_mV(v float64) *BMSMaster_JK_Cells_17_20
func (m *BMSMaster_JK_Cells_17_20) RawBMSMaster_JK_Cell18_mV() uint16
func (m *BMSMaster_JK_Cells_17_20) SetRawBMSMaster_JK_Cell18_mV(v uint16) *BMSMaster_JK_Cells_17_20

// BMSMaster_JK_Cell19_mV: bity 32|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_17_20) BMSMaster_JK_Cell19_mV() float64
func (m *BMSMaster_JK_Cells_17_20) SetBMSMaster_JK_Cell19_mV(v float64) *BMSMaster_JK_Cells_17_20
func (m *BMSMaster_JK_Cells_17_20) RawBMSMaster_JK_Cell19_mV() uint16
func (m *BMSMaster_JK_Cells_17_20) SetRawBMSMaster_JK_Cell19_mV(v uint16) *BMSMaster_JK_Cells_17_20

// BMSMaster_JK_Cell20_mV: bity 48|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_17_20) BMSMaster_JK_Cell20_mV() float64
func (m *BMSMaster_JK_Cells_17_20) SetBMSMaster_JK_Cell20_mV(v float64) *BMSMaster_JK_Cells_17_20
func (m *BMSMaster_JK_Cells_17_20) RawBMSMaster_JK_Cell20_mV() uint16
func (m *BMSMaster_JK_Cells_17_20) SetRawBMSMaster_JK_Cell20_mV(v uint16) *BMSMaster_JK_Cells_17_20
```

</details>

<details>
<summary><code>BMSMaster_JK_Cells_21</code> · 0x092 · std · DLC 2 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cell21_mV: bity 0|16, zakres [0, 5000], mV
func (m *BMSMaster_JK_Cells_21) BMSMaster_JK_Cell21_mV() float64
func (m *BMSMaster_JK_Cells_21) SetBMSMaster_JK_Cell21_mV(v float64) *BMSMaster_JK_Cells_21
func (m *BMSMaster_JK_Cells_21) RawBMSMaster_JK_Cell21_mV() uint16
func (m *BMSMaster_JK_Cells_21) SetRawBMSMaster_JK_Cell21_mV(v uint16) *BMSMaster_JK_Cells_21
```

</details>

<details>
<summary><code>BMSMaster_JK_Temp</code> · 0x093 · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_InternalTemp: bity 0|8, zakres [-40, 100], C
func (m *BMSMaster_JK_Temp) BMSMaster_JK_InternalTemp() float64
func (m *BMSMaster_JK_Temp) SetBMSMaster_JK_InternalTemp(v float64) *BMSMaster_JK_Temp
func (m *BMSMaster_JK_Temp) RawBMSMaster_JK_InternalTemp() int8
func (m *BMSMaster_JK_Temp) SetRawBMSMaster_JK_InternalTemp(v int8) *BMSMaster_JK_Temp

// BMSMaster_JK_ContactorTemp: bity 8|8, zakres [-40, 100], C
func (m *BMSMaster_JK_Temp) BMSMaster_JK_ContactorTemp() float64
func (m *BMSMaster_JK_Temp) SetBMSMaster_JK_ContactorTemp(v float64) *BMSMaster_JK_Temp
func (m *BMSMaster_JK_Temp) RawBMSMaster_JK_ContactorTemp() int8
func (m *BMSMaster_JK_Temp) SetRawBMSMaster_JK_ContactorTemp(v int8) *BMSMaster_JK_Temp

// BMSMaster_JK_ControlBowlTemp: bity 16|8, zakres [-40, 100], C
func (m *BMSMaster_JK_Temp) BMSMaster_JK_ControlBowlTemp() float64
func (m *BMSMaster_JK_Temp) SetBMSMaster_JK_ControlBowlTemp(v float64) *BMSMaster_JK_Temp
func (m *BMSMaster_JK_Temp) RawBMSMaster_JK_ControlBowlTemp() int8
func (m *BMSMaster_JK_Temp) SetRawBMSMaster_JK_ControlBowlTemp(v int8) *BMSMaster_JK_Temp
```

</details>

<details>
<summary><code>BMSMaster_JK_CycleStats</code> · 0x094 · std · DLC 8 · BMSMaster · co 1s</summary>

```go
// BMSMaster_JK_Cycles: bity 0|16
func (m *BMSMaster_JK_CycleStats) BMSMaster_JK_Cycles() uint16
func (m *BMSMaster_JK_CycleStats) SetBMSMaster_JK_Cycles(v uint16) *BMSMaster_JK_CycleStats

// BMSMaster_JK_CellCount: bity 16|8, zakres [0, 32]
func (m *BMSMaster_JK_CycleStats) BMSMaster_JK_CellCount() float64
func (m *BMSMaster_JK_CycleStats) SetBMSMaster_JK_CellCount(v float64) *BMSMaster_JK_CycleStats
func (m *BMSMaster_JK_CycleStats) RawBMSMaster_JK_CellCount() uint8
func (m *BMSMaster_JK_CycleStats) SetRawBMSMaster_JK_CellCount(v uint8) *BMSMaster_JK_CycleStats
```

</details>

<details>
<summary><code>BMSMaster_END</code> · 0x09F · std · DLC 8 · BMSMaster · co 1s</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>EngineLeft_STATIC_EMCY</code> · 0x0A6 · std · DLC 8 · EngineLeft</summary>

```go
// LeftMotorErrorMsg: bity 0|8
// manual p.214
func (m *EngineLeft_STATIC_EMCY) LeftMotorErrorMsg() uint8
func (m *EngineLeft_STATIC_EMCY) SetLeftMotorErrorMsg(v uint8) *EngineLeft_STATIC_EMCY
```

</details>

<details>
<summary><code>EngineRight_STATIC_EMCY</code> · 0x0A7 · std · DLC 8 · EngineRight</summary>

```go
// RightMotorErrorMsg: bity 0|8
// manual p.214
func (m *EngineRight_STATIC_EMCY) RightMotorErrorMsg() uint8
func (m *EngineRight_STATIC_EMCY) SetRightMotorErrorMsg(v uint8) *EngineRight_STATIC_EMCY
```

</details>

<details>
<summary><code>RCD_STATIC_NODE</code> · 0x0C0 · std · DLC 8 · RCD · co 2s</summary>

```go
// Error_Code: bity 0|16
func (m *RCD_STATIC_NODE) Error_Code() uint16
func (m *RCD_STATIC_NODE) SetError_Code(v uint16) *RCD_STATIC_NODE

// Reserved: bity 16|4
func (m *RCD_STATIC_NODE) Reserved() uint8
func (m *RCD_STATIC_NODE) SetReserved(v uint8) *RCD_STATIC_NODE

// Severity: bity 20|3
func (m *RCD_STATIC_NODE) Severity() uint8
func (m *RCD_STATIC_NODE) SetSeverity(v uint8) *RCD_STATIC_NODE

// Node_Execution_Halted: bity 23|1
func (m *RCD_STATIC_NODE) Node_Execution_Halted() bool
func (m *RCD_STATIC_NODE) SetNode_Execution_Halted(v bool) *RCD_STATIC_NODE

// Error_Sprecific_Data: bity 24|40
func (m *RCD_STATIC_NODE) Error_Sprecific_Data() uint64
func (m *RCD_STATIC_NODE) SetError_Sprecific_Data(v uint64) *RCD_STATIC_NODE
```

</details>

<details>
<summary><code>RCD_Status</code> · 0x0C1 · std · DLC 8 · RCD · co 1s</summary>

```go
// ChargingPortStatus: bity 0|2
func (m *RCD_Status) ChargingPortStatus() RCD_Status_ChargingPortStatus
func (m *RCD_Status) SetChargingPortStatus(v RCD_Status_ChargingPortStatus) *RCD_Status
```

```go
type RCD_Status_ChargingPortStatus uint8

const (
	RCD_Status_ChargingPortStatus_Disconnected RCD_Status_ChargingPortStatus = 0
	RCD_Status_ChargingPortStatus_Connected    RCD_Status_ChargingPortStatus = 1
	RCD_Status_ChargingPortStatus_Charging     RCD_Status_ChargingPortStatus = 2
)
```

</details>

<details>
<summary><code>RCD_STATIC_END</code> · 0x0DF · std · DLC 8 · RCD</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>EngineLeft_STATIC_TPDO1</code> · 0x1A6 · std · DLC 8 · EngineLeft</summary>

```go
// LeftMotorRPM: bity 0|16, zakres [-30000, 30000], rpm
func (m *EngineLeft_STATIC_TPDO1) LeftMotorRPM() float64
func (m *EngineLeft_STATIC_TPDO1) SetLeftMotorRPM(v float64) *EngineLeft_STATIC_TPDO1
func (m *EngineLeft_STATIC_TPDO1) RawLeftMotorRPM() int16
func (m *EngineLeft_STATIC_TPDO1) SetRawLeftMotorRPM(v int16) *EngineLeft_STATIC_TPDO1

// LeftMotorCurrent: bity 16|16, fiz = raw×0.1+0, zakres [-32768, 32767], A
func (m *EngineLeft_STATIC_TPDO1) LeftMotorCurrent() float64
func (m *EngineLeft_STATIC_TPDO1) SetLeftMotorCurrent(v float64) *EngineLeft_STATIC_TPDO1
func (m *EngineLeft_STATIC_TPDO1) RawLeftMotorCurrent() int16
func (m *EngineLeft_STATIC_TPDO1) SetRawLeftMotorCurrent(v int16) *EngineLeft_STATIC_TPDO1

// LeftMotorVoltage: bity 32|16, fiz = raw×0.01+0, zakres [0, 10500], V
func (m *EngineLeft_STATIC_TPDO1) LeftMotorVoltage() float64
func (m *EngineLeft_STATIC_TPDO1) SetLeftMotorVoltage(v float64) *EngineLeft_STATIC_TPDO1
func (m *EngineLeft_STATIC_TPDO1) RawLeftMotorVoltage() uint16
func (m *EngineLeft_STATIC_TPDO1) SetRawLeftMotorVoltage(v uint16) *EngineLeft_STATIC_TPDO1

// LeftMotorTorque: bity 48|16, zakres [-500, 500], Nm
func (m *EngineLeft_STATIC_TPDO1) LeftMotorTorque() float64
func (m *EngineLeft_STATIC_TPDO1) SetLeftMotorTorque(v float64) *EngineLeft_STATIC_TPDO1
func (m *EngineLeft_STATIC_TPDO1) RawLeftMotorTorque() int16
func (m *EngineLeft_STATIC_TPDO1) SetRawLeftMotorTorque(v int16) *EngineLeft_STATIC_TPDO1
```

</details>

<details>
<summary><code>EngineRight_STATIC_TPDO1</code> · 0x1A7 · std · DLC 8 · EngineRight</summary>

```go
// RightMotorRPM: bity 0|16, zakres [-30000, 30000], rpm
func (m *EngineRight_STATIC_TPDO1) RightMotorRPM() float64
func (m *EngineRight_STATIC_TPDO1) SetRightMotorRPM(v float64) *EngineRight_STATIC_TPDO1
func (m *EngineRight_STATIC_TPDO1) RawRightMotorRPM() int16
func (m *EngineRight_STATIC_TPDO1) SetRawRightMotorRPM(v int16) *EngineRight_STATIC_TPDO1

// RightMotorCurrent: bity 16|16, fiz = raw×0.1+0, zakres [-32768, 32767], A
func (m *EngineRight_STATIC_TPDO1) RightMotorCurrent() float64
func (m *EngineRight_STATIC_TPDO1) SetRightMotorCurrent(v float64) *EngineRight_STATIC_TPDO1
func (m *EngineRight_STATIC_TPDO1) RawRightMotorCurrent() int16
func (m *EngineRight_STATIC_TPDO1) SetRawRightMotorCurrent(v int16) *EngineRight_STATIC_TPDO1

// RightMotorVoltage: bity 32|16, fiz = raw×0.01+0, zakres [0, 10500], V
func (m *EngineRight_STATIC_TPDO1) RightMotorVoltage() float64
func (m *EngineRight_STATIC_TPDO1) SetRightMotorVoltage(v float64) *EngineRight_STATIC_TPDO1
func (m *EngineRight_STATIC_TPDO1) RawRightMotorVoltage() uint16
func (m *EngineRight_STATIC_TPDO1) SetRawRightMotorVoltage(v uint16) *EngineRight_STATIC_TPDO1

// RightMotorTorque: bity 48|16, zakres [-500, 500], Nm
func (m *EngineRight_STATIC_TPDO1) RightMotorTorque() float64
func (m *EngineRight_STATIC_TPDO1) SetRightMotorTorque(v float64) *EngineRight_STATIC_TPDO1
func (m *EngineRight_STATIC_TPDO1) RawRightMotorTorque() int16
func (m *EngineRight_STATIC_TPDO1) SetRawRightMotorTorque(v int16) *EngineRight_STATIC_TPDO1
```

</details>

<details>
<summary><code>JETSON_STATIC_NODE</code> · 0x200 · std · DLC 8 · JETSON</summary>

```go
// Error_Code: bity 0|16
func (m *JETSON_STATIC_NODE) Error_Code() uint16
func (m *JETSON_STATIC_NODE) SetError_Code(v uint16) *JETSON_STATIC_NODE

// Reserved: bity 16|4
func (m *JETSON_STATIC_NODE) Reserved() uint8
func (m *JETSON_STATIC_NODE) SetReserved(v uint8) *JETSON_STATIC_NODE

// Severity: bity 20|3
func (m *JETSON_STATIC_NODE) Severity() uint8
func (m *JETSON_STATIC_NODE) SetSeverity(v uint8) *JETSON_STATIC_NODE

// Node_Execution_Halted: bity 23|1
func (m *JETSON_STATIC_NODE) Node_Execution_Halted() bool
func (m *JETSON_STATIC_NODE) SetNode_Execution_Halted(v bool) *JETSON_STATIC_NODE

// Error_Specific_Data: bity 24|40
func (m *JETSON_STATIC_NODE) Error_Specific_Data() uint64
func (m *JETSON_STATIC_NODE) SetError_Specific_Data(v uint64) *JETSON_STATIC_NODE
```

</details>

<details>
<summary><code>JETSON_STATIC_ChildMode</code> · 0x201 · std · DLC 1 · JETSON</summary>

```go
// ThrottleLimiter: bity 0|8, zakres [0, 100]
func (m *JETSON_STATIC_ChildMode) ThrottleLimiter() float64
func (m *JETSON_STATIC_ChildMode) SetThrottleLimiter(v float64) *JETSON_STATIC_ChildMode
func (m *JETSON_STATIC_ChildMode) RawThrottleLimiter() uint8
func (m *JETSON_STATIC_ChildMode) SetRawThrottleLimiter(v uint8) *JETSON_STATIC_ChildMode
```

</details>

<details>
<summary><code>JETSON_STATIC_PedalSensitivity</code> · 0x202 · std · DLC 2 · JETSON</summary>

```go
// Function_Z: bity 0|16, fiz = raw×0.1+0, zakres [20, 300]
func (m *JETSON_STATIC_PedalSensitivity) Function_Z() float64
func (m *JETSON_STATIC_PedalSensitivity) SetFunction_Z(v float64) *JETSON_STATIC_PedalSensitivity
func (m *JETSON_STATIC_PedalSensitivity) RawFunction_Z() uint16
func (m *JETSON_STATIC_PedalSensitivity) SetRawFunction_Z(v uint16) *JETSON_STATIC_PedalSensitivity
```

</details>

<details>
<summary><code>JETSON_STATIC_TorqueVectoring</code> · 0x203 · std · DLC 1 · JETSON</summary>

```go
// TorqueVectoringGain: bity 0|8, zakres [0, 100], %
// Share of the calculated torque vectoring split applied to the rear wheels (0 - open differential, 100 - full split).
func (m *JETSON_STATIC_TorqueVectoring) TorqueVectoringGain() float64
func (m *JETSON_STATIC_TorqueVectoring) SetTorqueVectoringGain(v float64) *JETSON_STATIC_TorqueVectoring
func (m *JETSON_STATIC_TorqueVectoring) RawTorqueVectoringGain() uint8
func (m *JETSON_STATIC_TorqueVectoring) SetRawTorqueVectoringGain(v uint8) *JETSON_STATIC_TorqueVectoring
```

</details>

<details>
<summary><code>JETSON_STATIC_END</code> · 0x21F · std · DLC 8 · JETSON</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>JETSON_STATIC_EngineLeft_RPDO1</code> · 0x226 · std · DLC 8 · JETSON</summary>

```go
// LeftMotorThrottleComand: bity 0|16
func (m *JETSON_STATIC_EngineLeft_RPDO1) LeftMotorThrottleComand() int16
func (m *JETSON_STATIC_EngineLeft_RPDO1) SetLeftMotorThrottleComand(v int16) *JETSON_STATIC_EngineLeft_RPDO1
```

</details>

<details>
<summary><code>JETSON_STATIC_EngineRight_RPDO1</code> · 0x227 · std · DLC 8 · JETSON</summary>

```go
// RightMotorThrottleComand: bity 0|16
func (m *JETSON_STATIC_EngineRight_RPDO1) RightMotorThrottleComand() int16
func (m *JETSON_STATIC_EngineRight_RPDO1) SetRightMotorThrottleComand(v int16) *JETSON_STATIC_EngineRight_RPDO1
```

</details>

<details>
<summary><code>EngineLeft_STATIC_TPDO2</code> · 0x2A6 · std · DLC 8 · EngineLeft</summary>

```go
// LeftMotorControllerTemp: bity 0|16, fiz = raw×0.1+0, zakres [-1000, 3000], C
func (m *EngineLeft_STATIC_TPDO2) LeftMotorControllerTemp() float64
func (m *EngineLeft_STATIC_TPDO2) SetLeftMotorControllerTemp(v float64) *EngineLeft_STATIC_TPDO2
func (m *EngineLeft_STATIC_TPDO2) RawLeftMotorControllerTemp() int16
func (m *EngineLeft_STATIC_TPDO2) SetRawLeftMotorControllerTemp(v int16) *EngineLeft_STATIC_TPDO2

// LeftMotorContactorState: bity 16|8, zakres [0, 10]
func (m *EngineLeft_STATIC_TPDO2) LeftMotorContactorState() float64
func (m *EngineLeft_STATIC_TPDO2) SetLeftMotorContactorState(v float64) *EngineLeft_STATIC_TPDO2
func (m *EngineLeft_STATIC_TPDO2) RawLeftMotorContactorState() uint8
func (m *EngineLeft_STATIC_TPDO2) SetRawLeftMotorContactorState(v uint8) *EngineLeft_STATIC_TPDO2

// LeftMotorEMBrakeState: bity 24|8, zakres [0, 4]
func (m *EngineLeft_STATIC_TPDO2) LeftMotorEMBrakeState() float64
func (m *EngineLeft_STATIC_TPDO2) SetLeftMotorEMBrakeState(v float64) *EngineLeft_STATIC_TPDO2
func (m *EngineLeft_STATIC_TPDO2) RawLeftMotorEMBrakeState() uint8
func (m *EngineLeft_STATIC_TPDO2) SetRawLeftMotorEMBrakeState(v uint8) *EngineLeft_STATIC_TPDO2
```

</details>

<details>
<summary><code>EngineRight_STATIC_TPDO2</code> · 0x2A7 · std · DLC 8 · EngineRight</summary>

```go
// RightMotorControllerTemp: bity 0|16, fiz = raw×0.1+0, zakres [-1000, 3000], C
func (m *EngineRight_STATIC_TPDO2) RightMotorControllerTemp() float64
func (m *EngineRight_STATIC_TPDO2) SetRightMotorControllerTemp(v float64) *EngineRight_STATIC_TPDO2
func (m *EngineRight_STATIC_TPDO2) RawRightMotorControllerTemp() int16
func (m *EngineRight_STATIC_TPDO2) SetRawRightMotorControllerTemp(v int16) *EngineRight_STATIC_TPDO2

// RightMotorContactorState: bity 16|8, zakres [0, 10]
func (m *EngineRight_STATIC_TPDO2) RightMotorContactorState() float64
func (m *EngineRight_STATIC_TPDO2) SetRightMotorContactorState(v float64) *EngineRight_STATIC_TPDO2
func (m *EngineRight_STATIC_TPDO2) RawRightMotorContactorState() uint8
func (m *EngineRight_STATIC_TPDO2) SetRawRightMotorContactorState(v uint8) *EngineRight_STATIC_TPDO2

// RightMotorEMBrakeState: bity 24|8, zakres [0, 4]
func (m *EngineRight_STATIC_TPDO2) RightMotorEMBrakeState() float64
func (m *EngineRight_STATIC_TPDO2) SetRightMotorEMBrakeState(v float64) *EngineRight_STATIC_TPDO2
func (m *EngineRight_STATIC_TPDO2) RawRightMotorEMBrakeState() uint8
func (m *EngineRight_STATIC_TPDO2) SetRawRightMotorEMBrakeState(v uint8) *EngineRight_STATIC_TPDO2
```

</details>

<details>
<summary><code>SmallBMS_NODE</code> · 0x360 · std · DLC 8 · SmallBMS</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SmallBMS_END</code> · 0x37F · std · DLC 8 · SmallBMS</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>Dashboard_NODE</code> · 0x3E0 · std · DLC 8 · Dashboard · co 5s</summary>

```go
// Error_Code: bity 0|16
func (m *Dashboard_NODE) Error_Code() uint16
func (m *Dashboard_NODE) SetError_Code(v uint16) *Dashboard_NODE

// Reserved: bity 16|4
func (m *Dashboard_NODE) Reserved() uint8
func (m *Dashboard_NODE) SetReserved(v uint8) *Dashboard_NODE

// Severity: bity 20|3
func (m *Dashboard_NODE) Severity() uint8
func (m *Dashboard_NODE) SetSeverity(v uint8) *Dashboard_NODE

// Node_Execution_Halted: bity 23|1
func (m *Dashboard_NODE) Node_Execution_Halted() bool
func (m *Dashboard_NODE) SetNode_Execution_Halted(v bool) *Dashboard_NODE

// Error_Specific_Data: bity 24|40
func (m *Dashboard_NODE) Error_Specific_Data() uint64
func (m *Dashboard_NODE) SetError_Specific_Data(v uint64) *Dashboard_NODE
```

</details>

<details>
<summary><code>Dashboard_Control</code> · 0x3E1 · std · DLC 8 · Dashboard · co 100ms</summary>

```go
// Absolute_Encoder: bity 0|14, fiz = raw×0.06591796875+540, zakres [-540, 540], deg
// Validity flag for absolute encoder signal indicating whether the steering position data is correct and usable.
func (m *Dashboard_Control) Absolute_Encoder() float64
func (m *Dashboard_Control) SetAbsolute_Encoder(v float64) *Dashboard_Control
func (m *Dashboard_Control) RawAbsolute_Encoder() uint16
func (m *Dashboard_Control) SetRawAbsolute_Encoder(v uint16) *Dashboard_Control

// PRND: bity 14|2
// Gear selector position derived from ADC reading of PRND switch (4 discrete positions).
func (m *Dashboard_Control) PRND() Dashboard_Control_PRND
func (m *Dashboard_Control) SetPRND(v Dashboard_Control_PRND) *Dashboard_Control

// Mode: bity 16|1
func (m *Dashboard_Control) Mode() Dashboard_Control_Mode
func (m *Dashboard_Control) SetMode(v Dashboard_Control_Mode) *Dashboard_Control
```

```go
type Dashboard_Control_PRND uint8

const (
	Dashboard_Control_PRND_P Dashboard_Control_PRND = 0
	Dashboard_Control_PRND_R Dashboard_Control_PRND = 1
	Dashboard_Control_PRND_N Dashboard_Control_PRND = 2
	Dashboard_Control_PRND_D Dashboard_Control_PRND = 3
)
```

```go
type Dashboard_Control_Mode bool

const (
	Dashboard_Control_Mode_Normal  Dashboard_Control_Mode = false
	Dashboard_Control_Mode_Special Dashboard_Control_Mode = true
)
```

</details>

<details>
<summary><code>Dashboard_Lights</code> · 0x3E2 · std · DLC 1 · Dashboard</summary>

```go
// Headlights: bity 0|3
func (m *Dashboard_Lights) Headlights() Dashboard_Lights_Headlights
func (m *Dashboard_Lights) SetHeadlights(v Dashboard_Lights_Headlights) *Dashboard_Lights

// TurnSignal_Left: bity 3|2
func (m *Dashboard_Lights) TurnSignal_Left() Dashboard_Lights_TurnSignal_Left
func (m *Dashboard_Lights) SetTurnSignal_Left(v Dashboard_Lights_TurnSignal_Left) *Dashboard_Lights

// TurnSignal_Right: bity 5|2
func (m *Dashboard_Lights) TurnSignal_Right() Dashboard_Lights_TurnSignal_Right
func (m *Dashboard_Lights) SetTurnSignal_Right(v Dashboard_Lights_TurnSignal_Right) *Dashboard_Lights

// Emergency: bity 7|1
func (m *Dashboard_Lights) Emergency() Dashboard_Lights_Emergency
func (m *Dashboard_Lights) SetEmergency(v Dashboard_Lights_Emergency) *Dashboard_Lights
```

```go
type Dashboard_Lights_Headlights uint8

const (
	Dashboard_Lights_Headlights_OFF       Dashboard_Lights_Headlights = 0
	Dashboard_Lights_Headlights_AUTO      Dashboard_Lights_Headlights = 1
	Dashboard_Lights_Headlights_DAY       Dashboard_Lights_Headlights = 2
	Dashboard_Lights_Headlights_NIGHT     Dashboard_Lights_Headlights = 3
	Dashboard_Lights_Headlights_HIGHBEAMS Dashboard_Lights_Headlights = 4
)
```

```go
type Dashboard_Lights_TurnSignal_Left uint8

const (
	Dashboard_Lights_TurnSignal_Left_OFF  Dashboard_Lights_TurnSignal_Left = 0
	Dashboard_Lights_TurnSignal_Left_ONCE Dashboard_Lights_TurnSignal_Left = 1
	Dashboard_Lights_TurnSignal_Left_ON   Dashboard_Lights_TurnSignal_Left = 2
)
```

```go
type Dashboard_Lights_TurnSignal_Right uint8

const (
	Dashboard_Lights_TurnSignal_Right_OFF  Dashboard_Lights_TurnSignal_Right = 0
	Dashboard_Lights_TurnSignal_Right_ONCE Dashboard_Lights_TurnSignal_Right = 1
	Dashboard_Lights_TurnSignal_Right_ON   Dashboard_Lights_TurnSignal_Right = 2
)
```

```go
type Dashboard_Lights_Emergency bool

const (
	Dashboard_Lights_Emergency_OFF Dashboard_Lights_Emergency = false
	Dashboard_Lights_Emergency_ON  Dashboard_Lights_Emergency = true
)
```

</details>

<details>
<summary><code>Dashboard_Wipers</code> · 0x3E3 · std · DLC 1 · Dashboard</summary>

```go
// Status: bity 0|3
func (m *Dashboard_Wipers) Status() Dashboard_Wipers_Status
func (m *Dashboard_Wipers) SetStatus(v Dashboard_Wipers_Status) *Dashboard_Wipers
```

```go
type Dashboard_Wipers_Status uint8

const (
	Dashboard_Wipers_Status_OFFSerwoopenall         Dashboard_Wipers_Status = 0 // "OFF/Serwo open all"
	Dashboard_Wipers_Status_ONCE                    Dashboard_Wipers_Status = 1
	Dashboard_Wipers_Status_INTERVALSerwoopenmotbat Dashboard_Wipers_Status = 2 // "INTERVAL/Serwo open mot/bat"
	Dashboard_Wipers_Status_LOWSerwoopenmotcab      Dashboard_Wipers_Status = 3 // "LOW/Serwo open mot/cab"
	Dashboard_Wipers_Status_HIGHSerwocloseall       Dashboard_Wipers_Status = 4 // "HIGH/Serwo close all"
	Dashboard_Wipers_Status_BACK                    Dashboard_Wipers_Status = 5
	Dashboard_Wipers_Status_BACKFLUID               Dashboard_Wipers_Status = 6 // "BACK_FLUID"
	Dashboard_Wipers_Status_FLUID                   Dashboard_Wipers_Status = 7
)
```

</details>

<details>
<summary><code>Dashboard_CC</code> · 0x3E4 · std · DLC 0 · Dashboard</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>Dashboard_END</code> · 0x3FF · std · DLC 0 · Dashboard</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>MPPT_NODE</code> · 0x460 · std · DLC 8 · MPPT</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>MPPT_END</code> · 0x47F · std · DLC 8 · MPPT</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>CoolingBack_NODE</code> · 0x4E0 · std · DLC 8 · CoolingBack</summary>

```go
// ErrorCode: bity 0|16
func (m *CoolingBack_NODE) ErrorCode() uint16
func (m *CoolingBack_NODE) SetErrorCode(v uint16) *CoolingBack_NODE

// Reserved: bity 16|4
func (m *CoolingBack_NODE) Reserved() uint8
func (m *CoolingBack_NODE) SetReserved(v uint8) *CoolingBack_NODE

// Severity: bity 20|3
func (m *CoolingBack_NODE) Severity() uint8
func (m *CoolingBack_NODE) SetSeverity(v uint8) *CoolingBack_NODE

// Node_Execution_Halted: bity 23|1
func (m *CoolingBack_NODE) Node_Execution_Halted() bool
func (m *CoolingBack_NODE) SetNode_Execution_Halted(v bool) *CoolingBack_NODE

// Error_Specific_Data: bity 24|40
func (m *CoolingBack_NODE) Error_Specific_Data() uint64
func (m *CoolingBack_NODE) SetError_Specific_Data(v uint64) *CoolingBack_NODE
```

</details>

<details>
<summary><code>CoolingBack_Fan</code> · 0x4E1 · std · DLC 2 · CoolingBack</summary>

```go
// SpeedF1: bity 0|8, zakres [0, 100]
func (m *CoolingBack_Fan) SpeedF1() float64
func (m *CoolingBack_Fan) SetSpeedF1(v float64) *CoolingBack_Fan
func (m *CoolingBack_Fan) RawSpeedF1() uint8
func (m *CoolingBack_Fan) SetRawSpeedF1(v uint8) *CoolingBack_Fan

// SpeedF2: bity 8|8, zakres [0, 100]
func (m *CoolingBack_Fan) SpeedF2() float64
func (m *CoolingBack_Fan) SetSpeedF2(v float64) *CoolingBack_Fan
func (m *CoolingBack_Fan) RawSpeedF2() uint8
func (m *CoolingBack_Fan) SetRawSpeedF2(v uint8) *CoolingBack_Fan
```

</details>

<details>
<summary><code>CoolingBack_END</code> · 0x4FF · std · DLC 0 · CoolingBack</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>CoolingLeft_NODE</code> · 0x500 · std · DLC 8 · CoolingLeft</summary>

```go
// ErrorCode: bity 0|16
func (m *CoolingLeft_NODE) ErrorCode() uint16
func (m *CoolingLeft_NODE) SetErrorCode(v uint16) *CoolingLeft_NODE

// Reserved: bity 16|4
func (m *CoolingLeft_NODE) Reserved() uint8
func (m *CoolingLeft_NODE) SetReserved(v uint8) *CoolingLeft_NODE

// Severity: bity 20|3
func (m *CoolingLeft_NODE) Severity() uint8
func (m *CoolingLeft_NODE) SetSeverity(v uint8) *CoolingLeft_NODE

// Node_Execution_Halted: bity 23|1
func (m *CoolingLeft_NODE) Node_Execution_Halted() bool
func (m *CoolingLeft_NODE) SetNode_Execution_Halted(v bool) *CoolingLeft_NODE

// Error_Specific_Data: bity 24|40
func (m *CoolingLeft_NODE) Error_Specific_Data() uint64
func (m *CoolingLeft_NODE) SetError_Specific_Data(v uint64) *CoolingLeft_NODE
```

</details>

<details>
<summary><code>CoolingLeft_Sensor</code> · 0x501 · std · DLC 4 · CoolingLeft</summary>

```go
// Sensor_Temp: bity 0|16, zakres [-40, 80], C
func (m *CoolingLeft_Sensor) Sensor_Temp() float64
func (m *CoolingLeft_Sensor) SetSensor_Temp(v float64) *CoolingLeft_Sensor
func (m *CoolingLeft_Sensor) RawSensor_Temp() int16
func (m *CoolingLeft_Sensor) SetRawSensor_Temp(v int16) *CoolingLeft_Sensor

// Sensor_RH: bity 16|16, zakres [0, 99.9]
func (m *CoolingLeft_Sensor) Sensor_RH() float64
func (m *CoolingLeft_Sensor) SetSensor_RH(v float64) *CoolingLeft_Sensor
func (m *CoolingLeft_Sensor) RawSensor_RH() uint16
func (m *CoolingLeft_Sensor) SetRawSensor_RH(v uint16) *CoolingLeft_Sensor
```

</details>

<details>
<summary><code>CoolingLeft_Fan</code> · 0x502 · std · DLC 2 · CoolingLeft</summary>

```go
// SpeedF1: bity 0|8, zakres [0, 100]
func (m *CoolingLeft_Fan) SpeedF1() float64
func (m *CoolingLeft_Fan) SetSpeedF1(v float64) *CoolingLeft_Fan
func (m *CoolingLeft_Fan) RawSpeedF1() uint8
func (m *CoolingLeft_Fan) SetRawSpeedF1(v uint8) *CoolingLeft_Fan

// SpeedF2: bity 8|8, zakres [0, 100]
func (m *CoolingLeft_Fan) SpeedF2() float64
func (m *CoolingLeft_Fan) SetSpeedF2(v float64) *CoolingLeft_Fan
func (m *CoolingLeft_Fan) RawSpeedF2() uint8
func (m *CoolingLeft_Fan) SetRawSpeedF2(v uint8) *CoolingLeft_Fan
```

</details>

<details>
<summary><code>CoolingLeft_Serwo</code> · 0x503 · std · DLC 2 · CoolingLeft</summary>

```go
// PosSerwo1: bity 0|8, zakres [0, 100]
func (m *CoolingLeft_Serwo) PosSerwo1() float64
func (m *CoolingLeft_Serwo) SetPosSerwo1(v float64) *CoolingLeft_Serwo
func (m *CoolingLeft_Serwo) RawPosSerwo1() uint8
func (m *CoolingLeft_Serwo) SetRawPosSerwo1(v uint8) *CoolingLeft_Serwo

// PosSerwo2: bity 8|8, zakres [0, 100]
func (m *CoolingLeft_Serwo) PosSerwo2() float64
func (m *CoolingLeft_Serwo) SetPosSerwo2(v float64) *CoolingLeft_Serwo
func (m *CoolingLeft_Serwo) RawPosSerwo2() uint8
func (m *CoolingLeft_Serwo) SetRawPosSerwo2(v uint8) *CoolingLeft_Serwo
```

</details>

<details>
<summary><code>CoolingLeft_END</code> · 0x51F · std · DLC 0 · CoolingLeft</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>CoolingRight_NODE</code> · 0x520 · std · DLC 8 · CoolingRight</summary>

```go
// ErrorCode: bity 0|16
func (m *CoolingRight_NODE) ErrorCode() uint16
func (m *CoolingRight_NODE) SetErrorCode(v uint16) *CoolingRight_NODE

// Reserved: bity 16|4
func (m *CoolingRight_NODE) Reserved() uint8
func (m *CoolingRight_NODE) SetReserved(v uint8) *CoolingRight_NODE

// Severity: bity 20|3
func (m *CoolingRight_NODE) Severity() uint8
func (m *CoolingRight_NODE) SetSeverity(v uint8) *CoolingRight_NODE

// Node_Execution_Halted: bity 23|1
func (m *CoolingRight_NODE) Node_Execution_Halted() bool
func (m *CoolingRight_NODE) SetNode_Execution_Halted(v bool) *CoolingRight_NODE

// Error_Specific_Data: bity 24|40
func (m *CoolingRight_NODE) Error_Specific_Data() uint64
func (m *CoolingRight_NODE) SetError_Specific_Data(v uint64) *CoolingRight_NODE
```

</details>

<details>
<summary><code>CoolingRight_Sensor</code> · 0x521 · std · DLC 4 · CoolingRight</summary>

```go
// Sensor_Temp: bity 0|16, zakres [-40, 80], C
func (m *CoolingRight_Sensor) Sensor_Temp() float64
func (m *CoolingRight_Sensor) SetSensor_Temp(v float64) *CoolingRight_Sensor
func (m *CoolingRight_Sensor) RawSensor_Temp() int16
func (m *CoolingRight_Sensor) SetRawSensor_Temp(v int16) *CoolingRight_Sensor

// Sensor_RH: bity 16|16, zakres [0, 99.9]
func (m *CoolingRight_Sensor) Sensor_RH() float64
func (m *CoolingRight_Sensor) SetSensor_RH(v float64) *CoolingRight_Sensor
func (m *CoolingRight_Sensor) RawSensor_RH() uint16
func (m *CoolingRight_Sensor) SetRawSensor_RH(v uint16) *CoolingRight_Sensor
```

</details>

<details>
<summary><code>CoolingRight_Fan</code> · 0x522 · std · DLC 2 · CoolingRight</summary>

```go
// SpeedF1: bity 0|8, zakres [0, 100]
func (m *CoolingRight_Fan) SpeedF1() float64
func (m *CoolingRight_Fan) SetSpeedF1(v float64) *CoolingRight_Fan
func (m *CoolingRight_Fan) RawSpeedF1() uint8
func (m *CoolingRight_Fan) SetRawSpeedF1(v uint8) *CoolingRight_Fan

// SpeedF2: bity 8|8, zakres [0, 100]
func (m *CoolingRight_Fan) SpeedF2() float64
func (m *CoolingRight_Fan) SetSpeedF2(v float64) *CoolingRight_Fan
func (m *CoolingRight_Fan) RawSpeedF2() uint8
func (m *CoolingRight_Fan) SetRawSpeedF2(v uint8) *CoolingRight_Fan
```

</details>

<details>
<summary><code>CoolingRight_Serwo</code> · 0x523 · std · DLC 2 · CoolingRight</summary>

```go
// PosSerwo1: bity 0|8, zakres [0, 100]
func (m *CoolingRight_Serwo) PosSerwo1() float64
func (m *CoolingRight_Serwo) SetPosSerwo1(v float64) *CoolingRight_Serwo
func (m *CoolingRight_Serwo) RawPosSerwo1() uint8
func (m *CoolingRight_Serwo) SetRawPosSerwo1(v uint8) *CoolingRight_Serwo

// PosSerwo2: bity 8|8, zakres [0, 100]
func (m *CoolingRight_Serwo) PosSerwo2() float64
func (m *CoolingRight_Serwo) SetPosSerwo2(v float64) *CoolingRight_Serwo
func (m *CoolingRight_Serwo) RawPosSerwo2() uint8
func (m *CoolingRight_Serwo) SetRawPosSerwo2(v uint8) *CoolingRight_Serwo
```

</details>

<details>
<summary><code>CoolingRight_END</code> · 0x53F · std · DLC 0 · CoolingRight</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>CoolingMotor_NODE</code> · 0x540 · std · DLC 8 · CoolingMotor</summary>

```go
// ErrorCode: bity 0|16
func (m *CoolingMotor_NODE) ErrorCode() uint16
func (m *CoolingMotor_NODE) SetErrorCode(v uint16) *CoolingMotor_NODE

// Reserved: bity 16|4
func (m *CoolingMotor_NODE) Reserved() uint8
func (m *CoolingMotor_NODE) SetReserved(v uint8) *CoolingMotor_NODE

// Severity: bity 20|3
func (m *CoolingMotor_NODE) Severity() uint8
func (m *CoolingMotor_NODE) SetSeverity(v uint8) *CoolingMotor_NODE

// Node_Execution_Halted: bity 23|1
func (m *CoolingMotor_NODE) Node_Execution_Halted() bool
func (m *CoolingMotor_NODE) SetNode_Execution_Halted(v bool) *CoolingMotor_NODE

// Error_Specific_Data: bity 24|40
func (m *CoolingMotor_NODE) Error_Specific_Data() uint64
func (m *CoolingMotor_NODE) SetError_Specific_Data(v uint64) *CoolingMotor_NODE
```

</details>

<details>
<summary><code>CoolingMotor_Sensor</code> · 0x541 · std · DLC 4 · CoolingMotor</summary>

```go
// Sensor_Temp: bity 7|16 BE, fiz = raw×0.1+0, zakres [-40, 80], C
func (m *CoolingMotor_Sensor) Sensor_Temp() float64
func (m *CoolingMotor_Sensor) SetSensor_Temp(v float64) *CoolingMotor_Sensor
func (m *CoolingMotor_Sensor) RawSensor_Temp() int16
func (m *CoolingMotor_Sensor) SetRawSensor_Temp(v int16) *CoolingMotor_Sensor

// Sensor_RH: bity 23|16 BE, fiz = raw×0.1+0, zakres [0, 99.9]
func (m *CoolingMotor_Sensor) Sensor_RH() float64
func (m *CoolingMotor_Sensor) SetSensor_RH(v float64) *CoolingMotor_Sensor
func (m *CoolingMotor_Sensor) RawSensor_RH() uint16
func (m *CoolingMotor_Sensor) SetRawSensor_RH(v uint16) *CoolingMotor_Sensor
```

</details>

<details>
<summary><code>CoolingMotor_Fan</code> · 0x542 · std · DLC 2 · CoolingMotor</summary>

```go
// SpeedF1: bity 0|8, zakres [0, 100]
func (m *CoolingMotor_Fan) SpeedF1() float64
func (m *CoolingMotor_Fan) SetSpeedF1(v float64) *CoolingMotor_Fan
func (m *CoolingMotor_Fan) RawSpeedF1() uint8
func (m *CoolingMotor_Fan) SetRawSpeedF1(v uint8) *CoolingMotor_Fan

// SpeedF2: bity 8|8, zakres [0, 100]
func (m *CoolingMotor_Fan) SpeedF2() float64
func (m *CoolingMotor_Fan) SetSpeedF2(v float64) *CoolingMotor_Fan
func (m *CoolingMotor_Fan) RawSpeedF2() uint8
func (m *CoolingMotor_Fan) SetRawSpeedF2(v uint8) *CoolingMotor_Fan
```

</details>

<details>
<summary><code>CoolingMotor_Serwo</code> · 0x543 · std · DLC 2 · CoolingMotor</summary>

```go
// PosSerwo1: bity 0|8, zakres [0, 100]
func (m *CoolingMotor_Serwo) PosSerwo1() float64
func (m *CoolingMotor_Serwo) SetPosSerwo1(v float64) *CoolingMotor_Serwo
func (m *CoolingMotor_Serwo) RawPosSerwo1() uint8
func (m *CoolingMotor_Serwo) SetRawPosSerwo1(v uint8) *CoolingMotor_Serwo

// PosSerwo2: bity 8|8, zakres [0, 100]
func (m *CoolingMotor_Serwo) PosSerwo2() float64
func (m *CoolingMotor_Serwo) SetPosSerwo2(v float64) *CoolingMotor_Serwo
func (m *CoolingMotor_Serwo) RawPosSerwo2() uint8
func (m *CoolingMotor_Serwo) SetRawPosSerwo2(v uint8) *CoolingMotor_Serwo
```

</details>

<details>
<summary><code>CoolingMotor_END</code> · 0x55F · std · DLC 0 · CoolingMotor</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>LowVoltConverter_NODE</code> · 0x5C0 · std · DLC 8 · Converter</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>LowVoltConverter_END</code> · 0x5DF · std · DLC 8 · Converter</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SensorFR_NODE</code> · 0x640 · std · DLC 8 · SensorFR</summary>

```go
// Error_Code: bity 0|16
// Error code from csv error file
func (m *SensorFR_NODE) Error_Code() uint16
func (m *SensorFR_NODE) SetError_Code(v uint16) *SensorFR_NODE

// Reserved: bity 16|4
// Reserved for future use
func (m *SensorFR_NODE) Reserved() uint8
func (m *SensorFR_NODE) SetReserved(v uint8) *SensorFR_NODE

// Severity: bity 20|3
func (m *SensorFR_NODE) Severity() uint8
func (m *SensorFR_NODE) SetSeverity(v uint8) *SensorFR_NODE

// Node_Execution_Halted: bity 23|1
func (m *SensorFR_NODE) Node_Execution_Halted() bool
func (m *SensorFR_NODE) SetNode_Execution_Halted(v bool) *SensorFR_NODE

// Error_Specific_Data: bity 24|40
// Blob for error specific data (sensor reading, variable dump, etc. - depeneds of error)
func (m *SensorFR_NODE) Error_Specific_Data() uint64
func (m *SensorFR_NODE) SetError_Specific_Data(v uint64) *SensorFR_NODE
```

</details>

<details>
<summary><code>SensorFR_Wheel_Speed</code> · 0x641 · std · DLC 2 · SensorFR</summary>

```go
// SensorFR_Wheel_Speed: bity 0|16, fiz = raw×0.000839+0, zakres [0, 55], m/s
func (m *SensorFR_Wheel_Speed) SensorFR_Wheel_Speed() float64
func (m *SensorFR_Wheel_Speed) SetSensorFR_Wheel_Speed(v float64) *SensorFR_Wheel_Speed
func (m *SensorFR_Wheel_Speed) RawSensorFR_Wheel_Speed() uint16
func (m *SensorFR_Wheel_Speed) SetRawSensorFR_Wheel_Speed(v uint16) *SensorFR_Wheel_Speed
```

</details>

<details>
<summary><code>SensorFR_Suspension</code> · 0x642 · std · DLC 2 · SensorFR</summary>

```go
// SensorFR_Suspension: bity 0|16, fiz = raw×0.02+0, zakres [-75, 75], mm
func (m *SensorFR_Suspension) SensorFR_Suspension() float64
func (m *SensorFR_Suspension) SetSensorFR_Suspension(v float64) *SensorFR_Suspension
func (m *SensorFR_Suspension) RawSensorFR_Suspension() int16
func (m *SensorFR_Suspension) SetRawSensorFR_Suspension(v int16) *SensorFR_Suspension
```

</details>

<details>
<summary><code>SensorFR_Door_Sensor</code> · 0x643 · std · DLC 1 · SensorFR</summary>

```go
// SensorFR_Door_Sensor: bity 0|1
func (m *SensorFR_Door_Sensor) SensorFR_Door_Sensor() bool
func (m *SensorFR_Door_Sensor) SetSensorFR_Door_Sensor(v bool) *SensorFR_Door_Sensor
```

</details>

<details>
<summary><code>SensorFR_END</code> · 0x65F · std · DLC 8 · SensorFR</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SensorFL_NODE</code> · 0x660 · std · DLC 8 · SensorFL</summary>

```go
// Erro_Code: bity 0|16
func (m *SensorFL_NODE) Erro_Code() uint16
func (m *SensorFL_NODE) SetErro_Code(v uint16) *SensorFL_NODE

// Reserved: bity 16|4
// Reserved for future use
func (m *SensorFL_NODE) Reserved() uint8
func (m *SensorFL_NODE) SetReserved(v uint8) *SensorFL_NODE

// Severity: bity 20|3
func (m *SensorFL_NODE) Severity() uint8
func (m *SensorFL_NODE) SetSeverity(v uint8) *SensorFL_NODE

// Node_Execution_Halted: bity 23|1
// Error code from csv error file
func (m *SensorFL_NODE) Node_Execution_Halted() bool
func (m *SensorFL_NODE) SetNode_Execution_Halted(v bool) *SensorFL_NODE

// Error_Specific_Data: bity 24|40
// Blob for error specific data (sensor reading, variable dump, etc. - depeneds of error)
func (m *SensorFL_NODE) Error_Specific_Data() uint64
func (m *SensorFL_NODE) SetError_Specific_Data(v uint64) *SensorFL_NODE
```

</details>

<details>
<summary><code>SensorFL_Wheel_Speed</code> · 0x661 · std · DLC 2 · SensorFL</summary>

```go
// SensorFL_Wheel_Speed: bity 0|16, fiz = raw×0.000839+0, zakres [0, 55], m/s
func (m *SensorFL_Wheel_Speed) SensorFL_Wheel_Speed() float64
func (m *SensorFL_Wheel_Speed) SetSensorFL_Wheel_Speed(v float64) *SensorFL_Wheel_Speed
func (m *SensorFL_Wheel_Speed) RawSensorFL_Wheel_Speed() uint16
func (m *SensorFL_Wheel_Speed) SetRawSensorFL_Wheel_Speed(v uint16) *SensorFL_Wheel_Speed
```

</details>

<details>
<summary><code>SensorFL_Suspension</code> · 0x662 · std · DLC 2 · SensorFL</summary>

```go
// SensorFL_Suspension: bity 0|16, fiz = raw×0.02+0, zakres [-75, 75], mm
func (m *SensorFL_Suspension) SensorFL_Suspension() float64
func (m *SensorFL_Suspension) SetSensorFL_Suspension(v float64) *SensorFL_Suspension
func (m *SensorFL_Suspension) RawSensorFL_Suspension() int16
func (m *SensorFL_Suspension) SetRawSensorFL_Suspension(v int16) *SensorFL_Suspension
```

</details>

<details>
<summary><code>SensorFL_Door_Sensor</code> · 0x663 · std · DLC 1 · SensorFL</summary>

```go
// SensorFL_Door_Sensor: bity 0|1
func (m *SensorFL_Door_Sensor) SensorFL_Door_Sensor() bool
func (m *SensorFL_Door_Sensor) SetSensorFL_Door_Sensor(v bool) *SensorFL_Door_Sensor
```

</details>

<details>
<summary><code>SensorFL_END</code> · 0x675 · std · DLC 8 · SensorFL</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SensorRR_NODE</code> · 0x680 · std · DLC 8 · SensorRR</summary>

```go
// Erro_Code: bity 0|16
// Error code from csv error file
func (m *SensorRR_NODE) Erro_Code() uint16
func (m *SensorRR_NODE) SetErro_Code(v uint16) *SensorRR_NODE

// Reserved: bity 16|4
// Reserved for future use
func (m *SensorRR_NODE) Reserved() uint8
func (m *SensorRR_NODE) SetReserved(v uint8) *SensorRR_NODE

// Severity: bity 20|3
func (m *SensorRR_NODE) Severity() uint8
func (m *SensorRR_NODE) SetSeverity(v uint8) *SensorRR_NODE

// Node_Execution_Halted: bity 23|1
func (m *SensorRR_NODE) Node_Execution_Halted() bool
func (m *SensorRR_NODE) SetNode_Execution_Halted(v bool) *SensorRR_NODE

// Error_Specific_Data: bity 24|40
// Blob for error specific data (sensor reading, variable dump, etc. - depeneds of error)
func (m *SensorRR_NODE) Error_Specific_Data() uint64
func (m *SensorRR_NODE) SetError_Specific_Data(v uint64) *SensorRR_NODE
```

</details>

<details>
<summary><code>SensorRR_Wheel_Speed</code> · 0x681 · std · DLC 2 · SensorRR</summary>

```go
// SensorRR_Wheel_Speed: bity 0|16, fiz = raw×0.000839+0, zakres [0, 55], m/s
func (m *SensorRR_Wheel_Speed) SensorRR_Wheel_Speed() float64
func (m *SensorRR_Wheel_Speed) SetSensorRR_Wheel_Speed(v float64) *SensorRR_Wheel_Speed
func (m *SensorRR_Wheel_Speed) RawSensorRR_Wheel_Speed() uint16
func (m *SensorRR_Wheel_Speed) SetRawSensorRR_Wheel_Speed(v uint16) *SensorRR_Wheel_Speed
```

</details>

<details>
<summary><code>SensorRR_Suspension</code> · 0x682 · std · DLC 2 · SensorRR</summary>

```go
// SensorRR_Suspension: bity 0|16, fiz = raw×0.02+0, zakres [-75, 75], mm
func (m *SensorRR_Suspension) SensorRR_Suspension() float64
func (m *SensorRR_Suspension) SetSensorRR_Suspension(v float64) *SensorRR_Suspension
func (m *SensorRR_Suspension) RawSensorRR_Suspension() int16
func (m *SensorRR_Suspension) SetRawSensorRR_Suspension(v int16) *SensorRR_Suspension
```

</details>

<details>
<summary><code>SensorRR_Door_Sensor</code> · 0x683 · std · DLC 1 · SensorRR</summary>

```go
// SensorRR_Door_Sensor: bity 0|1
func (m *SensorRR_Door_Sensor) SensorRR_Door_Sensor() bool
func (m *SensorRR_Door_Sensor) SetSensorRR_Door_Sensor(v bool) *SensorRR_Door_Sensor
```

</details>

<details>
<summary><code>SensorRR_END</code> · 0x69F · std · DLC 8 · SensorRR</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>SensorRL_NODE</code> · 0x6A0 · std · DLC 8 · SensorRL</summary>

```go
// Error_Code: bity 0|16
// Error code from csv error file
func (m *SensorRL_NODE) Error_Code() uint16
func (m *SensorRL_NODE) SetError_Code(v uint16) *SensorRL_NODE

// Reserved: bity 16|4
// Reserved for future use
func (m *SensorRL_NODE) Reserved() uint8
func (m *SensorRL_NODE) SetReserved(v uint8) *SensorRL_NODE

// Severity: bity 20|3
func (m *SensorRL_NODE) Severity() uint8
func (m *SensorRL_NODE) SetSeverity(v uint8) *SensorRL_NODE

// Node_Execution_Halted: bity 23|1
func (m *SensorRL_NODE) Node_Execution_Halted() bool
func (m *SensorRL_NODE) SetNode_Execution_Halted(v bool) *SensorRL_NODE

// Error_Sprecific_Data: bity 24|40
// Blob for error specific data (sensor reading, variable dump, etc. - depeneds of error)
func (m *SensorRL_NODE) Error_Sprecific_Data() uint64
func (m *SensorRL_NODE) SetError_Sprecific_Data(v uint64) *SensorRL_NODE
```

</details>

<details>
<summary><code>SensorRL_Wheel_Speed</code> · 0x6A1 · std · DLC 2 · SensorRL</summary>

```go
// SensorRL_Wheel_Speed: bity 0|16, fiz = raw×0.000839+0, zakres [0, 55], m/s
func (m *SensorRL_Wheel_Speed) SensorRL_Wheel_Speed() float64
func (m *SensorRL_Wheel_Speed) SetSensorRL_Wheel_Speed(v float64) *SensorRL_Wheel_Speed
func (m *SensorRL_Wheel_Speed) RawSensorRL_Wheel_Speed() uint16
func (m *SensorRL_Wheel_Speed) SetRawSensorRL_Wheel_Speed(v uint16) *SensorRL_Wheel_Speed
```

</details>

<details>
<summary><code>SensorRL_Suspension</code> · 0x6A2 · std · DLC 2 · SensorRL</summary>

```go
// SensorRL_Suspension: bity 0|16, fiz = raw×0.02+0, zakres [-75, 55], m/s
func (m *SensorRL_Suspension) SensorRL_Suspension() float64
func (m *SensorRL_Suspension) SetSensorRL_Suspension(v float64) *SensorRL_Suspension
func (m *SensorRL_Suspension) RawSensorRL_Suspension() int16
func (m *SensorRL_Suspension) SetRawSensorRL_Suspension(v int16) *SensorRL_Suspension
```

</details>

<details>
<summary><code>SensorRL_Door_Sensor</code> · 0x6A3 · std · DLC 1 · SensorRL</summary>

```go
// SensorRL_Door_Sensor: bity 0|1
func (m *SensorRL_Door_Sensor) SensorRL_Door_Sensor() bool
func (m *SensorRL_Door_Sensor) SetSensorRL_Door_Sensor(v bool) *SensorRL_Door_Sensor
```

</details>

<details>
<summary><code>SensorRL_END</code> · 0x6BF · std · DLC 8 · SensorRL</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>EngineLeft_STATIC_NMT</code> · 0x726 · std · DLC 1 · EngineLeft</summary>

```go
// LeftMotorNMTState: bity 0|8
func (m *EngineLeft_STATIC_NMT) LeftMotorNMTState() EngineLeft_STATIC_NMT_LeftMotorNMTState
func (m *EngineLeft_STATIC_NMT) SetLeftMotorNMTState(v EngineLeft_STATIC_NMT_LeftMotorNMTState) *EngineLeft_STATIC_NMT
```

```go
type EngineLeft_STATIC_NMT_LeftMotorNMTState uint8

const (
	EngineLeft_STATIC_NMT_LeftMotorNMTState_BootUp         EngineLeft_STATIC_NMT_LeftMotorNMTState = 0
	EngineLeft_STATIC_NMT_LeftMotorNMTState_Stopped        EngineLeft_STATIC_NMT_LeftMotorNMTState = 4
	EngineLeft_STATIC_NMT_LeftMotorNMTState_Operational    EngineLeft_STATIC_NMT_LeftMotorNMTState = 5
	EngineLeft_STATIC_NMT_LeftMotorNMTState_PreOperational EngineLeft_STATIC_NMT_LeftMotorNMTState = 127 // "Pre-Operational"
)
```

</details>

<details>
<summary><code>EngineRight_STATIC_NMT</code> · 0x727 · std · DLC 1 · EngineRight</summary>

```go
// RightMotorNMTState: bity 0|8
func (m *EngineRight_STATIC_NMT) RightMotorNMTState() EngineRight_STATIC_NMT_RightMotorNMTState
func (m *EngineRight_STATIC_NMT) SetRightMotorNMTState(v EngineRight_STATIC_NMT_RightMotorNMTState) *EngineRight_STATIC_NMT
```

```go
type EngineRight_STATIC_NMT_RightMotorNMTState uint8

const (
	EngineRight_STATIC_NMT_RightMotorNMTState_Stopped        EngineRight_STATIC_NMT_RightMotorNMTState = 4
	EngineRight_STATIC_NMT_RightMotorNMTState_Operational    EngineRight_STATIC_NMT_RightMotorNMTState = 5
	EngineRight_STATIC_NMT_RightMotorNMTState_BootUp         EngineRight_STATIC_NMT_RightMotorNMTState = 9
	EngineRight_STATIC_NMT_RightMotorNMTState_PreOperational EngineRight_STATIC_NMT_RightMotorNMTState = 127 // "Pre-Operational"
)
```

</details>

<details>
<summary><code>LightsFR_NODE</code> · 0x740 · std · DLC 8 · LightsFR</summary>

```go
// Error_Code: bity 0|16
func (m *LightsFR_NODE) Error_Code() uint16
func (m *LightsFR_NODE) SetError_Code(v uint16) *LightsFR_NODE

// Reserved: bity 16|4
func (m *LightsFR_NODE) Reserved() uint8
func (m *LightsFR_NODE) SetReserved(v uint8) *LightsFR_NODE

// Severity: bity 20|3
func (m *LightsFR_NODE) Severity() uint8
func (m *LightsFR_NODE) SetSeverity(v uint8) *LightsFR_NODE

// Node_Execution_Halted: bity 23|1
func (m *LightsFR_NODE) Node_Execution_Halted() bool
func (m *LightsFR_NODE) SetNode_Execution_Halted(v bool) *LightsFR_NODE

// Error_Specific_Data: bity 24|40
func (m *LightsFR_NODE) Error_Specific_Data() uint64
func (m *LightsFR_NODE) SetError_Specific_Data(v uint64) *LightsFR_NODE
```

</details>

<details>
<summary><code>LightsFR_Status</code> · 0x741 · std · DLC 1 · LightsFR</summary>

```go
// smallLens1: bity 0|1
func (m *LightsFR_Status) SmallLens1() LightsFR_Status_smallLens1
func (m *LightsFR_Status) SetsmallLens1(v LightsFR_Status_smallLens1) *LightsFR_Status

// smallLens2: bity 1|1
func (m *LightsFR_Status) SmallLens2() LightsFR_Status_smallLens2
func (m *LightsFR_Status) SetsmallLens2(v LightsFR_Status_smallLens2) *LightsFR_Status

// direction: bity 2|1
func (m *LightsFR_Status) Direction() LightsFR_Status_direction
func (m *LightsFR_Status) Setdirection(v LightsFR_Status_direction) *LightsFR_Status

// day: bity 3|1
func (m *LightsFR_Status) Day() LightsFR_Status_day
func (m *LightsFR_Status) Setday(v LightsFR_Status_day) *LightsFR_Status

// sideDirection: bity 4|1
func (m *LightsFR_Status) SideDirection() LightsFR_Status_sideDirection
func (m *LightsFR_Status) SetsideDirection(v LightsFR_Status_sideDirection) *LightsFR_Status

// headlights: bity 5|1
func (m *LightsFR_Status) Headlights() LightsFR_Status_headlights
func (m *LightsFR_Status) Setheadlights(v LightsFR_Status_headlights) *LightsFR_Status

// highBeams: bity 6|1
func (m *LightsFR_Status) HighBeams() LightsFR_Status_highBeams
func (m *LightsFR_Status) SethighBeams(v LightsFR_Status_highBeams) *LightsFR_Status
```

```go
type LightsFR_Status_smallLens1 bool

const (
	LightsFR_Status_smallLens1_Off LightsFR_Status_smallLens1 = false
	LightsFR_Status_smallLens1_On  LightsFR_Status_smallLens1 = true
)
```

```go
type LightsFR_Status_smallLens2 bool

const (
	LightsFR_Status_smallLens2_Off LightsFR_Status_smallLens2 = false
	LightsFR_Status_smallLens2_On  LightsFR_Status_smallLens2 = true
)
```

```go
type LightsFR_Status_direction bool

const (
	LightsFR_Status_direction_Off LightsFR_Status_direction = false
	LightsFR_Status_direction_On  LightsFR_Status_direction = true
)
```

```go
type LightsFR_Status_day bool

const (
	LightsFR_Status_day_Off LightsFR_Status_day = false
	LightsFR_Status_day_On  LightsFR_Status_day = true
)
```

```go
type LightsFR_Status_sideDirection bool

const (
	LightsFR_Status_sideDirection_Off LightsFR_Status_sideDirection = false
	LightsFR_Status_sideDirection_On  LightsFR_Status_sideDirection = true
)
```

```go
type LightsFR_Status_headlights bool

const (
	LightsFR_Status_headlights_Off LightsFR_Status_headlights = false
	LightsFR_Status_headlights_On  LightsFR_Status_headlights = true
)
```

```go
type LightsFR_Status_highBeams bool

const (
	LightsFR_Status_highBeams_Off LightsFR_Status_highBeams = false
	LightsFR_Status_highBeams_On  LightsFR_Status_highBeams = true
)
```

</details>

<details>
<summary><code>LightsFR_END</code> · 0x75F · std · DLC 8 · LightsFR</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>LightsFL_NODE</code> · 0x760 · std · DLC 8 · LightsFL</summary>

```go
// Error_Code: bity 0|16
func (m *LightsFL_NODE) Error_Code() uint16
func (m *LightsFL_NODE) SetError_Code(v uint16) *LightsFL_NODE

// Reserved: bity 16|4
func (m *LightsFL_NODE) Reserved() uint8
func (m *LightsFL_NODE) SetReserved(v uint8) *LightsFL_NODE

// Severity: bity 20|3
func (m *LightsFL_NODE) Severity() uint8
func (m *LightsFL_NODE) SetSeverity(v uint8) *LightsFL_NODE

// Node_Execution_Halted: bity 23|1
func (m *LightsFL_NODE) Node_Execution_Halted() bool
func (m *LightsFL_NODE) SetNode_Execution_Halted(v bool) *LightsFL_NODE

// Error_Specific_Data: bity 24|40
func (m *LightsFL_NODE) Error_Specific_Data() uint64
func (m *LightsFL_NODE) SetError_Specific_Data(v uint64) *LightsFL_NODE
```

</details>

<details>
<summary><code>LightsFL_Status</code> · 0x761 · std · DLC 1 · LightsFL</summary>

```go
// smallLens1: bity 0|1
func (m *LightsFL_Status) SmallLens1() LightsFL_Status_smallLens1
func (m *LightsFL_Status) SetsmallLens1(v LightsFL_Status_smallLens1) *LightsFL_Status

// smallLens2: bity 1|1
func (m *LightsFL_Status) SmallLens2() LightsFL_Status_smallLens2
func (m *LightsFL_Status) SetsmallLens2(v LightsFL_Status_smallLens2) *LightsFL_Status

// direction: bity 2|1
func (m *LightsFL_Status) Direction() LightsFL_Status_direction
func (m *LightsFL_Status) Setdirection(v LightsFL_Status_direction) *LightsFL_Status

// day: bity 3|1
func (m *LightsFL_Status) Day() LightsFL_Status_day
func (m *LightsFL_Status) Setday(v LightsFL_Status_day) *LightsFL_Status

// sideDirection: bity 4|1
func (m *LightsFL_Status) SideDirection() LightsFL_Status_sideDirection
func (m *LightsFL_Status) SetsideDirection(v LightsFL_Status_sideDirection) *LightsFL_Status

// headlights: bity 5|1
func (m *LightsFL_Status) Headlights() LightsFL_Status_headlights
func (m *LightsFL_Status) Setheadlights(v LightsFL_Status_headlights) *LightsFL_Status

// highBeams: bity 6|1
func (m *LightsFL_Status) HighBeams() LightsFL_Status_highBeams
func (m *LightsFL_Status) SethighBeams(v LightsFL_Status_highBeams) *LightsFL_Status
```

```go
type LightsFL_Status_smallLens1 bool

const (
	LightsFL_Status_smallLens1_Off LightsFL_Status_smallLens1 = false
	LightsFL_Status_smallLens1_On  LightsFL_Status_smallLens1 = true
)
```

```go
type LightsFL_Status_smallLens2 bool

const (
	LightsFL_Status_smallLens2_Off LightsFL_Status_smallLens2 = false
	LightsFL_Status_smallLens2_On  LightsFL_Status_smallLens2 = true
)
```

```go
type LightsFL_Status_direction bool

const (
	LightsFL_Status_direction_Off LightsFL_Status_direction = false
	LightsFL_Status_direction_On  LightsFL_Status_direction = true
)
```

```go
type LightsFL_Status_day bool

const (
	LightsFL_Status_day_Off LightsFL_Status_day = false
	LightsFL_Status_day_On  LightsFL_Status_day = true
)
```

```go
type LightsFL_Status_sideDirection bool

const (
	LightsFL_Status_sideDirection_Off LightsFL_Status_sideDirection = false
	LightsFL_Status_sideDirection_On  LightsFL_Status_sideDirection = true
)
```

```go
type LightsFL_Status_headlights bool

const (
	LightsFL_Status_headlights_Off LightsFL_Status_headlights = false
	LightsFL_Status_headlights_On  LightsFL_Status_headlights = true
)
```

```go
type LightsFL_Status_highBeams bool

const (
	LightsFL_Status_highBeams_Off LightsFL_Status_highBeams = false
	LightsFL_Status_highBeams_On  LightsFL_Status_highBeams = true
)
```

</details>

<details>
<summary><code>LightsFL_END</code> · 0x77F · std · DLC 8 · LightsFL</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>LightsRR_NODE</code> · 0x780 · std · DLC 8 · LightsRR</summary>

```go
// Error_Code: bity 0|16
func (m *LightsRR_NODE) Error_Code() uint16
func (m *LightsRR_NODE) SetError_Code(v uint16) *LightsRR_NODE

// Reserved: bity 16|4
func (m *LightsRR_NODE) Reserved() uint8
func (m *LightsRR_NODE) SetReserved(v uint8) *LightsRR_NODE

// Severity: bity 20|3
func (m *LightsRR_NODE) Severity() uint8
func (m *LightsRR_NODE) SetSeverity(v uint8) *LightsRR_NODE

// Node_Execution_Halted: bity 23|1
func (m *LightsRR_NODE) Node_Execution_Halted() bool
func (m *LightsRR_NODE) SetNode_Execution_Halted(v bool) *LightsRR_NODE

// Error_Specific_Data: bity 24|40
func (m *LightsRR_NODE) Error_Specific_Data() uint64
func (m *LightsRR_NODE) SetError_Specific_Data(v uint64) *LightsRR_NODE
```

</details>

<details>
<summary><code>LightsRR_Status</code> · 0x781 · std · DLC 1 · LightsRR</summary>

```go
// reverse: bity 0|1
func (m *LightsRR_Status) Reverse() LightsRR_Status_reverse
func (m *LightsRR_Status) Setreverse(v LightsRR_Status_reverse) *LightsRR_Status

// sideStop: bity 1|1
func (m *LightsRR_Status) SideStop() LightsRR_Status_sideStop
func (m *LightsRR_Status) SetsideStop(v LightsRR_Status_sideStop) *LightsRR_Status

// direction: bity 2|1
func (m *LightsRR_Status) Direction() LightsRR_Status_direction
func (m *LightsRR_Status) Setdirection(v LightsRR_Status_direction) *LightsRR_Status

// positionCircles: bity 3|1
func (m *LightsRR_Status) PositionCircles() LightsRR_Status_positionCircles
func (m *LightsRR_Status) SetpositionCircles(v LightsRR_Status_positionCircles) *LightsRR_Status

// safeState: bity 4|1
func (m *LightsRR_Status) SafeState() LightsRR_Status_safeState
func (m *LightsRR_Status) SetsafeState(v LightsRR_Status_safeState) *LightsRR_Status

// middleStop: bity 5|1
func (m *LightsRR_Status) MiddleStop() LightsRR_Status_middleStop
func (m *LightsRR_Status) SetmiddleStop(v LightsRR_Status_middleStop) *LightsRR_Status

// positionSide: bity 6|1
func (m *LightsRR_Status) PositionSide() LightsRR_Status_positionSide
func (m *LightsRR_Status) SetpositionSide(v LightsRR_Status_positionSide) *LightsRR_Status
```

```go
type LightsRR_Status_reverse bool

const (
	LightsRR_Status_reverse_Off LightsRR_Status_reverse = false
	LightsRR_Status_reverse_On  LightsRR_Status_reverse = true
)
```

```go
type LightsRR_Status_sideStop bool

const (
	LightsRR_Status_sideStop_Off LightsRR_Status_sideStop = false
	LightsRR_Status_sideStop_On  LightsRR_Status_sideStop = true
)
```

```go
type LightsRR_Status_direction bool

const (
	LightsRR_Status_direction_Off LightsRR_Status_direction = false
	LightsRR_Status_direction_On  LightsRR_Status_direction = true
)
```

```go
type LightsRR_Status_positionCircles bool

const (
	LightsRR_Status_positionCircles_Off LightsRR_Status_positionCircles = false
	LightsRR_Status_positionCircles_On  LightsRR_Status_positionCircles = true
)
```

```go
type LightsRR_Status_safeState bool

const (
	LightsRR_Status_safeState_Off LightsRR_Status_safeState = false
	LightsRR_Status_safeState_On  LightsRR_Status_safeState = true
)
```

```go
type LightsRR_Status_middleStop bool

const (
	LightsRR_Status_middleStop_Off LightsRR_Status_middleStop = false
	LightsRR_Status_middleStop_On  LightsRR_Status_middleStop = true
)
```

```go
type LightsRR_Status_positionSide bool

const (
	LightsRR_Status_positionSide_Off LightsRR_Status_positionSide = false
	LightsRR_Status_positionSide_On  LightsRR_Status_positionSide = true
)
```

</details>

<details>
<summary><code>LightsRR_END</code> · 0x79F · std · DLC 8 · LightsRR</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>LightsRL_NODE</code> · 0x7A0 · std · DLC 8 · LightsRL</summary>

```go
// Error_Code: bity 0|16
func (m *LightsRL_NODE) Error_Code() uint16
func (m *LightsRL_NODE) SetError_Code(v uint16) *LightsRL_NODE

// Reserved: bity 16|4
func (m *LightsRL_NODE) Reserved() uint8
func (m *LightsRL_NODE) SetReserved(v uint8) *LightsRL_NODE

// Severity: bity 20|3
func (m *LightsRL_NODE) Severity() uint8
func (m *LightsRL_NODE) SetSeverity(v uint8) *LightsRL_NODE

// Node_Execution_Halted: bity 23|1
func (m *LightsRL_NODE) Node_Execution_Halted() bool
func (m *LightsRL_NODE) SetNode_Execution_Halted(v bool) *LightsRL_NODE

// Error_Specific_Data: bity 24|40
func (m *LightsRL_NODE) Error_Specific_Data() uint64
func (m *LightsRL_NODE) SetError_Specific_Data(v uint64) *LightsRL_NODE
```

</details>

<details>
<summary><code>LightsRL_Status</code> · 0x7A1 · std · DLC 1 · LightsRL</summary>

```go
// reverse: bity 0|1
func (m *LightsRL_Status) Reverse() LightsRL_Status_reverse
func (m *LightsRL_Status) Setreverse(v LightsRL_Status_reverse) *LightsRL_Status

// sideStop: bity 1|1
func (m *LightsRL_Status) SideStop() LightsRL_Status_sideStop
func (m *LightsRL_Status) SetsideStop(v LightsRL_Status_sideStop) *LightsRL_Status

// direction: bity 2|1
func (m *LightsRL_Status) Direction() LightsRL_Status_direction
func (m *LightsRL_Status) Setdirection(v LightsRL_Status_direction) *LightsRL_Status

// positionCircles: bity 3|1
func (m *LightsRL_Status) PositionCircles() LightsRL_Status_positionCircles
func (m *LightsRL_Status) SetpositionCircles(v LightsRL_Status_positionCircles) *LightsRL_Status

// safeState: bity 4|1
func (m *LightsRL_Status) SafeState() LightsRL_Status_safeState
func (m *LightsRL_Status) SetsafeState(v LightsRL_Status_safeState) *LightsRL_Status

// positionWhole: bity 5|1
func (m *LightsRL_Status) PositionWhole() LightsRL_Status_positionWhole
func (m *LightsRL_Status) SetpositionWhole(v LightsRL_Status_positionWhole) *LightsRL_Status

// positionSide: bity 6|1
func (m *LightsRL_Status) PositionSide() LightsRL_Status_positionSide
func (m *LightsRL_Status) SetpositionSide(v LightsRL_Status_positionSide) *LightsRL_Status
```

```go
type LightsRL_Status_reverse bool

const (
	LightsRL_Status_reverse_Off LightsRL_Status_reverse = false
	LightsRL_Status_reverse_On  LightsRL_Status_reverse = true
)
```

```go
type LightsRL_Status_sideStop bool

const (
	LightsRL_Status_sideStop_Off LightsRL_Status_sideStop = false
	LightsRL_Status_sideStop_On  LightsRL_Status_sideStop = true
)
```

```go
type LightsRL_Status_direction bool

const (
	LightsRL_Status_direction_Off LightsRL_Status_direction = false
	LightsRL_Status_direction_On  LightsRL_Status_direction = true
)
```

```go
type LightsRL_Status_positionCircles bool

const (
	LightsRL_Status_positionCircles_Off LightsRL_Status_positionCircles = false
	LightsRL_Status_positionCircles_On  LightsRL_Status_positionCircles = true
)
```

```go
type LightsRL_Status_safeState bool

const (
	LightsRL_Status_safeState_Off LightsRL_Status_safeState = false
	LightsRL_Status_safeState_On  LightsRL_Status_safeState = true
)
```

```go
type LightsRL_Status_positionWhole bool

const (
	LightsRL_Status_positionWhole_Off LightsRL_Status_positionWhole = false
	LightsRL_Status_positionWhole_On  LightsRL_Status_positionWhole = true
)
```

```go
type LightsRL_Status_positionSide bool

const (
	LightsRL_Status_positionSide_Off LightsRL_Status_positionSide = false
	LightsRL_Status_positionSide_On  LightsRL_Status_positionSide = true
)
```

</details>

<details>
<summary><code>LightsRL_END</code> · 0x7BF · std · DLC 8 · LightsRL</summary>

Brak sygnałów — tylko metody wspólne.

</details>

<details>
<summary><code>RCD_STATIC_Charger1Comms</code> · 0x1806E5F4 · ext · DLC 8 · RCD · co 1s</summary>

```go
// MaxChargVolt: bity 7|16 BE, fiz = raw×0.1+0, V
// .1V/byte offset:0 e.g. Vset=3201, its corresponding 320.1V
func (m *RCD_STATIC_Charger1Comms) MaxChargVolt() float64
func (m *RCD_STATIC_Charger1Comms) SetMaxChargVolt(v float64) *RCD_STATIC_Charger1Comms
func (m *RCD_STATIC_Charger1Comms) RawMaxChargVolt() uint16
func (m *RCD_STATIC_Charger1Comms) SetRawMaxChargVolt(v uint16) *RCD_STATIC_Charger1Comms

// MaxChargCurr: bity 23|16 BE, fiz = raw×0.1+0, A
// .1A/byte offset:0 e.g. Iset=582, its corresponding 58.2A
func (m *RCD_STATIC_Charger1Comms) MaxChargCurr() float64
func (m *RCD_STATIC_Charger1Comms) SetMaxChargCurr(v float64) *RCD_STATIC_Charger1Comms
func (m *RCD_STATIC_Charger1Comms) RawMaxChargCurr() uint16
func (m *RCD_STATIC_Charger1Comms) SetRawMaxChargCurr(v uint16) *RCD_STATIC_Charger1Comms

// Control: bity 39|8 BE, fiz = raw×0.1+0
func (m *RCD_STATIC_Charger1Comms) Control() float64
func (m *RCD_STATIC_Charger1Comms) SetControl(v float64) *RCD_STATIC_Charger1Comms
func (m *RCD_STATIC_Charger1Comms) RawControl() RCD_STATIC_Charger1Comms_Control
func (m *RCD_STATIC_Charger1Comms) SetRawControl(v RCD_STATIC_Charger1Comms_Control) *RCD_STATIC_Charger1Comms
```

```go
type RCD_STATIC_Charger1Comms_Control uint8

const (
	RCD_STATIC_Charger1Comms_Control_Startcharging RCD_STATIC_Charger1Comms_Control = 0 // "Start charging"
	RCD_STATIC_Charger1Comms_Control_Stopcharging  RCD_STATIC_Charger1Comms_Control = 1 // "Stop charging"
)
```

</details>

<details>
<summary><code>RCD_STATIC_Charger2Comms</code> · 0x1806E7F4 · ext · DLC 8 · RCD · co 1s</summary>

```go
// MaxChargVolt: bity 7|16 BE, fiz = raw×0.1+0, V
// .1V/byte offset:0 e.g. Vset=3201, its corresponding 320.1V
func (m *RCD_STATIC_Charger2Comms) MaxChargVolt() float64
func (m *RCD_STATIC_Charger2Comms) SetMaxChargVolt(v float64) *RCD_STATIC_Charger2Comms
func (m *RCD_STATIC_Charger2Comms) RawMaxChargVolt() uint16
func (m *RCD_STATIC_Charger2Comms) SetRawMaxChargVolt(v uint16) *RCD_STATIC_Charger2Comms

// MaxChargCurr: bity 23|16 BE, fiz = raw×0.1+0, A
// .1A/byte offset:0 e.g. Iset=582, its corresponding 58.2A
func (m *RCD_STATIC_Charger2Comms) MaxChargCurr() float64
func (m *RCD_STATIC_Charger2Comms) SetMaxChargCurr(v float64) *RCD_STATIC_Charger2Comms
func (m *RCD_STATIC_Charger2Comms) RawMaxChargCurr() uint16
func (m *RCD_STATIC_Charger2Comms) SetRawMaxChargCurr(v uint16) *RCD_STATIC_Charger2Comms

// Control: bity 39|8 BE, fiz = raw×0.1+0
func (m *RCD_STATIC_Charger2Comms) Control() float64
func (m *RCD_STATIC_Charger2Comms) SetControl(v float64) *RCD_STATIC_Charger2Comms
func (m *RCD_STATIC_Charger2Comms) RawControl() RCD_STATIC_Charger2Comms_Control
func (m *RCD_STATIC_Charger2Comms) SetRawControl(v RCD_STATIC_Charger2Comms_Control) *RCD_STATIC_Charger2Comms
```

```go
type RCD_STATIC_Charger2Comms_Control uint8

const (
	RCD_STATIC_Charger2Comms_Control_Startcharging RCD_STATIC_Charger2Comms_Control = 0 // "Start charging"
	RCD_STATIC_Charger2Comms_Control_Stopcharging  RCD_STATIC_Charger2Comms_Control = 1 // "Stop charging"
)
```

</details>

<details>
<summary><code>RCD_STATIC_Charger3Comms</code> · 0x1806E8F4 · ext · DLC 8 · RCD · co 1s</summary>

```go
// MaxChargVolt: bity 7|16 BE, fiz = raw×0.1+0, V
// .1V/byte offset:0 e.g. Vset=3201, its corresponding 320.1V
func (m *RCD_STATIC_Charger3Comms) MaxChargVolt() float64
func (m *RCD_STATIC_Charger3Comms) SetMaxChargVolt(v float64) *RCD_STATIC_Charger3Comms
func (m *RCD_STATIC_Charger3Comms) RawMaxChargVolt() uint16
func (m *RCD_STATIC_Charger3Comms) SetRawMaxChargVolt(v uint16) *RCD_STATIC_Charger3Comms

// MaxChargCurr: bity 23|16 BE, fiz = raw×0.1+0, A
// .1A/byte offset:0 e.g. Iset=582, its corresponding 58.2A
func (m *RCD_STATIC_Charger3Comms) MaxChargCurr() float64
func (m *RCD_STATIC_Charger3Comms) SetMaxChargCurr(v float64) *RCD_STATIC_Charger3Comms
func (m *RCD_STATIC_Charger3Comms) RawMaxChargCurr() uint16
func (m *RCD_STATIC_Charger3Comms) SetRawMaxChargCurr(v uint16) *RCD_STATIC_Charger3Comms

// Control: bity 39|8 BE, fiz = raw×0.1+0
func (m *RCD_STATIC_Charger3Comms) Control() float64
func (m *RCD_STATIC_Charger3Comms) SetControl(v float64) *RCD_STATIC_Charger3Comms
func (m *RCD_STATIC_Charger3Comms) RawControl() RCD_STATIC_Charger3Comms_Control
func (m *RCD_STATIC_Charger3Comms) SetRawControl(v RCD_STATIC_Charger3Comms_Control) *RCD_STATIC_Charger3Comms
```

```go
type RCD_STATIC_Charger3Comms_Control uint8

const (
	RCD_STATIC_Charger3Comms_Control_Startcharging RCD_STATIC_Charger3Comms_Control = 0 // "Start charging"
	RCD_STATIC_Charger3Comms_Control_Stopcharging  RCD_STATIC_Charger3Comms_Control = 1 // "Stop charging"
)
```

</details>

<details>
<summary><code>Charger1_STATIC_OUT</code> · 0x18FF50E5 · ext · DLC 8 · Charger1</summary>

```go
// Charger1OutputVoltage: bity 7|16 BE, fiz = raw×0.1+0, zakres [440, 990], V
func (m *Charger1_STATIC_OUT) Charger1OutputVoltage() float64
func (m *Charger1_STATIC_OUT) SetCharger1OutputVoltage(v float64) *Charger1_STATIC_OUT
func (m *Charger1_STATIC_OUT) RawCharger1OutputVoltage() uint16
func (m *Charger1_STATIC_OUT) SetRawCharger1OutputVoltage(v uint16) *Charger1_STATIC_OUT

// Charger1OutputCurrent: bity 23|16 BE, fiz = raw×0.1+0, zakres [0, 400], A
func (m *Charger1_STATIC_OUT) Charger1OutputCurrent() float64
func (m *Charger1_STATIC_OUT) SetCharger1OutputCurrent(v float64) *Charger1_STATIC_OUT
func (m *Charger1_STATIC_OUT) RawCharger1OutputCurrent() uint16
func (m *Charger1_STATIC_OUT) SetRawCharger1OutputCurrent(v uint16) *Charger1_STATIC_OUT

// Charger1HardwareFailure: bity 32|1 BE
func (m *Charger1_STATIC_OUT) Charger1HardwareFailure() Charger1_STATIC_OUT_Charger1HardwareFailure
func (m *Charger1_STATIC_OUT) SetCharger1HardwareFailure(v Charger1_STATIC_OUT_Charger1HardwareFailure) *Charger1_STATIC_OUT

// Charger1Temperature: bity 33|1 BE
func (m *Charger1_STATIC_OUT) Charger1Temperature() Charger1_STATIC_OUT_Charger1Temperature
func (m *Charger1_STATIC_OUT) SetCharger1Temperature(v Charger1_STATIC_OUT_Charger1Temperature) *Charger1_STATIC_OUT

// Charger1InputVoltage: bity 34|1 BE
func (m *Charger1_STATIC_OUT) Charger1InputVoltage() Charger1_STATIC_OUT_Charger1InputVoltage
func (m *Charger1_STATIC_OUT) SetCharger1InputVoltage(v Charger1_STATIC_OUT_Charger1InputVoltage) *Charger1_STATIC_OUT

// Charger1StaringState: bity 35|1 BE
func (m *Charger1_STATIC_OUT) Charger1StaringState() Charger1_STATIC_OUT_Charger1StaringState
func (m *Charger1_STATIC_OUT) SetCharger1StaringState(v Charger1_STATIC_OUT_Charger1StaringState) *Charger1_STATIC_OUT

// Charger1CommunicationState: bity 36|1 BE
func (m *Charger1_STATIC_OUT) Charger1CommunicationState() Charger1_STATIC_OUT_Charger1CommunicationState
func (m *Charger1_STATIC_OUT) SetCharger1CommunicationState(v Charger1_STATIC_OUT_Charger1CommunicationState) *Charger1_STATIC_OUT
```

```go
type Charger1_STATIC_OUT_Charger1HardwareFailure bool

const (
	Charger1_STATIC_OUT_Charger1HardwareFailure_Normal          Charger1_STATIC_OUT_Charger1HardwareFailure = false
	Charger1_STATIC_OUT_Charger1HardwareFailure_Hardwarefailure Charger1_STATIC_OUT_Charger1HardwareFailure = true // "Hardware failure"
)
```

```go
type Charger1_STATIC_OUT_Charger1Temperature bool

const (
	Charger1_STATIC_OUT_Charger1Temperature_Normal             Charger1_STATIC_OUT_Charger1Temperature = false
	Charger1_STATIC_OUT_Charger1Temperature_Overtempprotection Charger1_STATIC_OUT_Charger1Temperature = true // "Over temp protection"
)
```

```go
type Charger1_STATIC_OUT_Charger1InputVoltage bool

const (
	Charger1_STATIC_OUT_Charger1InputVoltage_Normal Charger1_STATIC_OUT_Charger1InputVoltage = false
	Charger1_STATIC_OUT_Charger1InputVoltage_Wrong  Charger1_STATIC_OUT_Charger1InputVoltage = true
)
```

```go
type Charger1_STATIC_OUT_Charger1StaringState bool

const (
	Charger1_STATIC_OUT_Charger1StaringState_Charging Charger1_STATIC_OUT_Charger1StaringState = false
	Charger1_STATIC_OUT_Charger1StaringState_Turnoff  Charger1_STATIC_OUT_Charger1StaringState = true // "Turn off"
)
```

```go
type Charger1_STATIC_OUT_Charger1CommunicationState bool

const (
	Charger1_STATIC_OUT_Charger1CommunicationState_Normal  Charger1_STATIC_OUT_Charger1CommunicationState = false
	Charger1_STATIC_OUT_Charger1CommunicationState_Timeout Charger1_STATIC_OUT_Charger1CommunicationState = true // "Time-out"
)
```

</details>

<details>
<summary><code>Charger2_STATIC_OUT</code> · 0x18FF50E7 · ext · DLC 8 · Charger2</summary>

```go
// Charger2OutputVoltage: bity 7|16 BE, fiz = raw×0.1+0, zakres [440, 990], V
func (m *Charger2_STATIC_OUT) Charger2OutputVoltage() float64
func (m *Charger2_STATIC_OUT) SetCharger2OutputVoltage(v float64) *Charger2_STATIC_OUT
func (m *Charger2_STATIC_OUT) RawCharger2OutputVoltage() uint16
func (m *Charger2_STATIC_OUT) SetRawCharger2OutputVoltage(v uint16) *Charger2_STATIC_OUT

// Charger2OutputCurrent: bity 23|16 BE, fiz = raw×0.1+0, zakres [0, 400], A
func (m *Charger2_STATIC_OUT) Charger2OutputCurrent() float64
func (m *Charger2_STATIC_OUT) SetCharger2OutputCurrent(v float64) *Charger2_STATIC_OUT
func (m *Charger2_STATIC_OUT) RawCharger2OutputCurrent() uint16
func (m *Charger2_STATIC_OUT) SetRawCharger2OutputCurrent(v uint16) *Charger2_STATIC_OUT

// Charger2HardwareFailure: bity 32|1 BE
func (m *Charger2_STATIC_OUT) Charger2HardwareFailure() Charger2_STATIC_OUT_Charger2HardwareFailure
func (m *Charger2_STATIC_OUT) SetCharger2HardwareFailure(v Charger2_STATIC_OUT_Charger2HardwareFailure) *Charger2_STATIC_OUT

// Charger2Temperature: bity 33|1 BE
func (m *Charger2_STATIC_OUT) Charger2Temperature() Charger2_STATIC_OUT_Charger2Temperature
func (m *Charger2_STATIC_OUT) SetCharger2Temperature(v Charger2_STATIC_OUT_Charger2Temperature) *Charger2_STATIC_OUT

// Charger2InputVoltage: bity 34|1 BE
func (m *Charger2_STATIC_OUT) Charger2InputVoltage() Charger2_STATIC_OUT_Charger2InputVoltage
func (m *Charger2_STATIC_OUT) SetCharger2InputVoltage(v Charger2_STATIC_OUT_Charger2InputVoltage) *Charger2_STATIC_OUT

// Charger2StaringState: bity 35|1 BE
func (m *Charger2_STATIC_OUT) Charger2StaringState() Charger2_STATIC_OUT_Charger2StaringState
func (m *Charger2_STATIC_OUT) SetCharger2StaringState(v Charger2_STATIC_OUT_Charger2StaringState) *Charger2_STATIC_OUT

// Charger2CommunicationState: bity 36|1 BE
func (m *Charger2_STATIC_OUT) Charger2CommunicationState() Charger2_STATIC_OUT_Charger2CommunicationState
func (m *Charger2_STATIC_OUT) SetCharger2CommunicationState(v Charger2_STATIC_OUT_Charger2CommunicationState) *Charger2_STATIC_OUT
```

```go
type Charger2_STATIC_OUT_Charger2HardwareFailure bool

const (
	Charger2_STATIC_OUT_Charger2HardwareFailure_Normal          Charger2_STATIC_OUT_Charger2HardwareFailure = false
	Charger2_STATIC_OUT_Charger2HardwareFailure_Hardwarefailure Charger2_STATIC_OUT_Charger2HardwareFailure = true // "Hardware failure"
)
```

```go
type Charger2_STATIC_OUT_Charger2Temperature bool

const (
	Charger2_STATIC_OUT_Charger2Temperature_Normal             Charger2_STATIC_OUT_Charger2Temperature = false
	Charger2_STATIC_OUT_Charger2Temperature_Overtempprotection Charger2_STATIC_OUT_Charger2Temperature = true // "Over temp protection"
)
```

```go
type Charger2_STATIC_OUT_Charger2InputVoltage bool

const (
	Charger2_STATIC_OUT_Charger2InputVoltage_Normal Charger2_STATIC_OUT_Charger2InputVoltage = false
	Charger2_STATIC_OUT_Charger2InputVoltage_Wrong  Charger2_STATIC_OUT_Charger2InputVoltage = true
)
```

```go
type Charger2_STATIC_OUT_Charger2StaringState bool

const (
	Charger2_STATIC_OUT_Charger2StaringState_Charging Charger2_STATIC_OUT_Charger2StaringState = false
	Charger2_STATIC_OUT_Charger2StaringState_Turnoff  Charger2_STATIC_OUT_Charger2StaringState = true // "Turn off"
)
```

```go
type Charger2_STATIC_OUT_Charger2CommunicationState bool

const (
	Charger2_STATIC_OUT_Charger2CommunicationState_Normal  Charger2_STATIC_OUT_Charger2CommunicationState = false
	Charger2_STATIC_OUT_Charger2CommunicationState_Timeout Charger2_STATIC_OUT_Charger2CommunicationState = true // "Time-out"
)
```

</details>

<details>
<summary><code>Charger3_STATIC_OUT</code> · 0x18FF50E8 · ext · DLC 8 · Charger3</summary>

```go
// Charger3OutputVoltage: bity 7|16 BE, fiz = raw×0.1+0, zakres [440, 990], V
func (m *Charger3_STATIC_OUT) Charger3OutputVoltage() float64
func (m *Charger3_STATIC_OUT) SetCharger3OutputVoltage(v float64) *Charger3_STATIC_OUT
func (m *Charger3_STATIC_OUT) RawCharger3OutputVoltage() uint16
func (m *Charger3_STATIC_OUT) SetRawCharger3OutputVoltage(v uint16) *Charger3_STATIC_OUT

// Charger3OutputCurrent: bity 23|16 BE, fiz = raw×0.1+0, zakres [0, 400], A
func (m *Charger3_STATIC_OUT) Charger3OutputCurrent() float64
func (m *Charger3_STATIC_OUT) SetCharger3OutputCurrent(v float64) *Charger3_STATIC_OUT
func (m *Charger3_STATIC_OUT) RawCharger3OutputCurrent() uint16
func (m *Charger3_STATIC_OUT) SetRawCharger3OutputCurrent(v uint16) *Charger3_STATIC_OUT

// Charger3HardwareFailure: bity 32|1 BE
func (m *Charger3_STATIC_OUT) Charger3HardwareFailure() Charger3_STATIC_OUT_Charger3HardwareFailure
func (m *Charger3_STATIC_OUT) SetCharger3HardwareFailure(v Charger3_STATIC_OUT_Charger3HardwareFailure) *Charger3_STATIC_OUT

// Charger3Temperature: bity 33|1 BE
func (m *Charger3_STATIC_OUT) Charger3Temperature() Charger3_STATIC_OUT_Charger3Temperature
func (m *Charger3_STATIC_OUT) SetCharger3Temperature(v Charger3_STATIC_OUT_Charger3Temperature) *Charger3_STATIC_OUT

// Charger3InputVoltage: bity 34|1 BE
func (m *Charger3_STATIC_OUT) Charger3InputVoltage() Charger3_STATIC_OUT_Charger3InputVoltage
func (m *Charger3_STATIC_OUT) SetCharger3InputVoltage(v Charger3_STATIC_OUT_Charger3InputVoltage) *Charger3_STATIC_OUT

// Charger3StaringState: bity 35|1 BE
func (m *Charger3_STATIC_OUT) Charger3StaringState() Charger3_STATIC_OUT_Charger3StaringState
func (m *Charger3_STATIC_OUT) SetCharger3StaringState(v Charger3_STATIC_OUT_Charger3StaringState) *Charger3_STATIC_OUT

// Charger3CommunicationState: bity 36|1 BE
func (m *Charger3_STATIC_OUT) Charger3CommunicationState() Charger3_STATIC_OUT_Charger3CommunicationState
func (m *Charger3_STATIC_OUT) SetCharger3CommunicationState(v Charger3_STATIC_OUT_Charger3CommunicationState) *Charger3_STATIC_OUT
```

```go
type Charger3_STATIC_OUT_Charger3HardwareFailure bool

const (
	Charger3_STATIC_OUT_Charger3HardwareFailure_Normal          Charger3_STATIC_OUT_Charger3HardwareFailure = false
	Charger3_STATIC_OUT_Charger3HardwareFailure_Hardwarefailure Charger3_STATIC_OUT_Charger3HardwareFailure = true // "Hardware failure"
)
```

```go
type Charger3_STATIC_OUT_Charger3Temperature bool

const (
	Charger3_STATIC_OUT_Charger3Temperature_Normal             Charger3_STATIC_OUT_Charger3Temperature = false
	Charger3_STATIC_OUT_Charger3Temperature_Overtempprotection Charger3_STATIC_OUT_Charger3Temperature = true // "Over temp protection"
)
```

```go
type Charger3_STATIC_OUT_Charger3InputVoltage bool

const (
	Charger3_STATIC_OUT_Charger3InputVoltage_Normal Charger3_STATIC_OUT_Charger3InputVoltage = false
	Charger3_STATIC_OUT_Charger3InputVoltage_Wrong  Charger3_STATIC_OUT_Charger3InputVoltage = true
)
```

```go
type Charger3_STATIC_OUT_Charger3StaringState bool

const (
	Charger3_STATIC_OUT_Charger3StaringState_Charging Charger3_STATIC_OUT_Charger3StaringState = false
	Charger3_STATIC_OUT_Charger3StaringState_Turnoff  Charger3_STATIC_OUT_Charger3StaringState = true // "Turn off"
)
```

```go
type Charger3_STATIC_OUT_Charger3CommunicationState bool

const (
	Charger3_STATIC_OUT_Charger3CommunicationState_Normal  Charger3_STATIC_OUT_Charger3CommunicationState = false
	Charger3_STATIC_OUT_Charger3CommunicationState_Timeout Charger3_STATIC_OUT_Charger3CommunicationState = true // "Time-out"
)
```

</details>
