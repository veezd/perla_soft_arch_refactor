# API wygenerowanego pakietu CAN (`CAN_DB.dbc.go`)

Ten dokument opisuje, co udostępnia kod wygenerowany przez `cantool` (biblioteka
[`go.einride.tech/can`](https://github.com/einride/can-go), v0.17.0) z pliku
[`can-db/CAN_DB.dbc`](../../can-db/CAN_DB.dbc). Po lekturze nie trzeba zaglądać do
[`generated/CAN_DB.dbc.go`](generated/CAN_DB.dbc.go) (ok. 29 tys. linii) — wystarczy znać
nazwę wiadomości i sygnału z DBC, a resztę da się z nich wywnioskować.

Wszystkie przykłady zostały skompilowane i uruchomione na tym pakiecie; komentarze `// →`
pokazują faktyczny wynik.

---

## Spis treści

1. [Szybki start](#1-szybki-start)
2. [Mapa pakietu](#2-mapa-pakietu)
3. [Konwencja nazw: DBC → Go](#3-konwencja-nazw-dbc--go)
4. [Struktura wiadomości (`<Msg>`)](#4-struktura-wiadomości-msg)
5. [Sygnały: typy, wartości fizyczne i surowe](#5-sygnały-typy-wartości-fizyczne-i-surowe)
6. [Typy wyliczeniowe sygnałów (`<Msg>_<Signal>`)](#6-typy-wyliczeniowe-sygnałów-msg_signal)
7. [Interfejsy `<Msg>Reader` i `<Msg>Writer`](#7-interfejsy-msgreader-i-msgwriter)
8. [Interfejsy z biblioteki einride](#8-interfejsy-z-biblioteki-einride)
9. [Deskryptory: `Messages()`, `Nodes()`, `Database()`](#9-deskryptory-messages-nodes-database)
10. [Czego pakiet NIE generuje](#10-czego-pakiet-nie-generuje)
11. [Przykład end-to-end: SocketCAN](#11-przykład-end-to-end-socketcan)
12. [Pułapki](#12-pułapki)
13. [Znane problemy w obecnym DBC](#13-znane-problemy-w-obecnym-dbc)
14. [Załącznik: katalog wiadomości](#14-załącznik-katalog-wiadomości)

---

## 1. Szybki start

```go
import candb "can-bridge/generated" // nazwa pakietu to CANDBcan; alias skraca zapis

// Kodowanie: struktura → ramka CAN
msg := candb.NewPedals_JTSN_WORKS().
    SetAccelPedal(42).
    SetSteering(-12.3)
frame := msg.Frame()
fmt.Println(frame) // → 041#00002A85FF

// Dekodowanie: ramka CAN → struktura (gdy znasz typ)
var p candb.Pedals_JTSN_WORKS
if err := p.UnmarshalFrame(frame); err != nil { /* zła ramka */ }
fmt.Println(p.AccelPedal(), p.Steering()) // → 42 -12.3

// Dekodowanie: dowolna ramka z busa (gdy nie znasz typu)
m, err := candb.Messages().UnmarshalFrame(frame)
if err == nil {
    fmt.Println(m) // → {BrakesLinear: 0%, BrakesHall: 0%, AccelPedal: 42%, Steering: -12.3mm}
}
```

To pokrywa 90% użycia. Reszta dokumentu wyjaśnia, co dokładnie się dzieje i gdzie są haczyki.

---

## 2. Mapa pakietu

Dla **każdej** z 117 wiadomości w DBC generowany jest ten sam zestaw elementów. Do tego dochodzi
kilka elementów globalnych.

```
pakiet CANDBcan
│
├── dla każdej wiadomości <Msg> (np. Pedals_JTSN_WORKS):
│   ├── type <Msg> struct                 ← wartości sygnałów (pola prywatne)
│   ├── func New<Msg>() *<Msg>            ← konstruktor
│   ├── type <Msg>Reader interface        ← tylko odczyt
│   ├── type <Msg>Writer interface        ← tylko zapis
│   ├── type <Msg>Descriptor struct       ← metadane: ID, DLC, bity sygnałów, skale…
│   └── dla każdego sygnału z tabelą wartości (VAL_):
│       ├── type <Msg>_<Signal> uint8|bool   ← typ wyliczeniowy
│       ├── const <Msg>_<Signal>_<Nazwa>     ← nazwane wartości
│       └── func (<Msg>_<Signal>) String()
│
└── elementy globalne:
    ├── func Messages() *MessagesDescriptor   ← deskryptory wszystkich wiadomości
    │   ├── .UnmarshalFrame(can.Frame)        ← dekoder „po ID”
    │   └── .Database()                       ← cała baza DBC jako dane
    └── func Nodes() *NodesDescriptor         ← deskryptory węzłów (BU_)
```

Przepływ danych:

```
           SetX(...)                 Frame() / MarshalFrame()
 Twój kod ──────────►  <Msg> struct  ─────────────────────────►  can.Frame ──► bus
           X()       ◄──────────────  ◄─────────────────────────
                                      UnmarshalFrame(frame)
                                      Messages().UnmarshalFrame(frame)
```

Struktura `<Msg>` przechowuje **surowe** (zakodowane) wartości sygnałów. Gettery i settery
„fizyczne” przeliczają je w locie według skali/offsetu z DBC.

---

## 3. Konwencja nazw: DBC → Go

| Element w DBC | Identyfikator Go | Przykład |
|---|---|---|
| Plik `CAN_DB.dbc` | pakiet `CANDBcan` | `import candb "can-bridge/generated"` |
| Wiadomość `BO_ 65 Pedals_JTSN_WORKS` | typ `Pedals_JTSN_WORKS` | `candb.Pedals_JTSN_WORKS` |
| — | konstruktor `New<Msg>` | `candb.NewPedals_JTSN_WORKS()` |
| — | interfejsy `<Msg>Reader`, `<Msg>Writer` | `candb.Pedals_JTSN_WORKSReader` |
| — | deskryptor `<Msg>Descriptor` | `candb.Messages().Pedals_JTSN_WORKS` |
| Sygnał `SG_ AccelPedal` | getter `AccelPedal()`, setter `SetAccelPedal(v)` | `msg.AccelPedal()` |
| Sygnał skalowany | dodatkowo `RawAccelPedal()`, `SetRawAccelPedal(v)` | `msg.RawSteering()` |
| `VAL_ 993 PRND 0 "P" 1 "R" …` | typ `Dashboard_Control_PRND` | `candb.Dashboard_Control_PRND` |
| — | stałe `<Msg>_<Signal>_<Opis>` | `candb.Dashboard_Control_PRND_D` |
| Węzeł `BU_: Pedals` | pole `Nodes().Pedals` | `candb.Nodes().Pedals.Name` |

Uwagi do nazw:

- **Getter zawsze zaczyna się wielką literą, setter dokleja `Set` bez zmiany wielkości liter.**
  Dla sygnałów z DBC pisanych małą literą wychodzi niesymetrycznie:
  sygnał `headlights` → getter `Headlights()`, ale setter `Setheadlights(...)`.
  Typ wyliczeniowy zachowuje oryginalną nazwę: `LightsFR_Status_headlights`.
- Stałe enumów są oczyszczane z niedozwolonych znaków: opis `"MORE_HALF"` →
  `CoolingCabinManual_FanManual_MOREHALF` (ale `String()` zwraca oryginalne `"MORE_HALF"`).

---

## 4. Struktura wiadomości (`<Msg>`)

Każda wiadomość to struktura z prywatnymi polami (`xxx_<Signal>`). Nie da się ich ustawić
bezpośrednio — tylko przez metody poniżej. Dzięki temu struktura **zawsze** zawiera wartości
mieszczące się w zakresie bitowym sygnału i zawsze da się ją zakodować do ramki.

Wartość zerowa struktury (`var m candb.X`) jest poprawna i równoważna `candb.NewX()`.

### `New<Msg>() *<Msg>`

Tworzy wiadomość z wyzerowanymi sygnałami (wywołuje `Reset()`).

```go
d := candb.NewDashboard_Control()
fmt.Println(d) // → {Absolute_Encoder: 540deg, PRND: P, Mode: Normal}
```

> Wartość `540deg` to nie błąd generatora, tylko DBC — patrz [§13](#13-znane-problemy-w-obecnym-dbc).

### `(*<Msg>) Reset()`

Zeruje wszystkie surowe wartości sygnałów (`0` / `false`). Pozwala wielokrotnie używać tej
samej struktury bez alokacji.

```go
d := candb.NewDashboard_Control().SetPRND(candb.Dashboard_Control_PRND_D)
d.Reset()
fmt.Println(d.PRND()) // → P
```

### Gettery `(*<Msg>) <Signal>()`

Zwracają wartość sygnału. Typ zwracany zależy od rodzaju sygnału — szczegóły w [§5](#5-sygnały-typy-wartości-fizyczne-i-surowe):

```go
p.AccelPedal()   // float64 – wartość fizyczna (sygnał ma zakres 0..100 %)
p.RawSteering()  // int16   – wartość surowa, tak jak leży w bitach ramki
d.PRND()         // Dashboard_Control_PRND – typ wyliczeniowy
s.Node_Execution_Halted() // bool – sygnał 1-bitowy
s.ErrorCode()    // uint16 – zwykła liczba
```

### Settery `(*<Msg>) Set<Signal>(v) *<Msg>`

Ustawiają sygnał i **zwracają wskaźnik na tę samą wiadomość**, więc można je łańcuchować.
Wartości spoza zakresu są **przycinane** (saturacja), nigdy nie zwracają błędu.

```go
msg := candb.NewSafeState_NODE().
    SetErrorCode(0x1234).
    SetNode_Execution_Halted(true)
fmt.Println(msg)
// → {ErrorCode: 4660, Reserved: 0, Severity: 0, Node_Execution_Halted: true, Error_Specific_Data: 0}
```

### `(*<Msg>) Frame() can.Frame`

Koduje wiadomość do ramki CAN. Ustawia `ID`, `IsExtended` i `Length` (DLC) z DBC oraz upakowuje
bity sygnałów (z uwzględnieniem endianness). Nie może się nie udać.

```go
f := candb.NewCharger1_STATIC_OUT().SetCharger1OutputVoltage(400).Frame()
fmt.Println(f.ID, f.IsExtended, f.Length) // → 419385573 true 8   (0x18FF50E5)
```

### `(*<Msg>) MarshalFrame() (can.Frame, error)`

To samo co `Frame()`, ale z sygnaturą interfejsu `can.FrameMarshaler`. Błąd zawsze jest `nil`.
Istnieje po to, żeby wiadomość dało się przekazać do funkcji bibliotecznych, np.
`socketcan.Transmitter.TransmitMessage(ctx, msg)`.

### `(*<Msg>) UnmarshalFrame(f can.Frame) error`

Dekoduje ramkę do struktury. **Najpierw sprawdza**, czy ramka pasuje do wiadomości, i zwraca
błąd, jeśli:

| Warunek | Przykładowy błąd |
|---|---|
| inne ID | `unmarshal Pedals_JTSN_WORKS: expects ID 65 (got 3E1#00… with ID 993)` |
| inna długość (DLC) | `unmarshal Pedals_JTSN_WORKS: expects length 5 (got 041#0A002A with length 3)` |
| ramka RTR (remote) | `… expects non-remote frame …` |
| ramka standardowa zamiast rozszerzonej (lub odwrotnie) | `… expects extended ID …` |

```go
var p candb.Pedals_JTSN_WORKS
if err := p.UnmarshalFrame(frame); err != nil {
    log.Printf("odrzucona ramka: %v", err)
    return
}
```

Przy błędzie struktura pozostaje niezmieniona.

### `(*<Msg>) CopyFrom(o <Msg>Reader) *<Msg>`

Kopiuje wszystkie sygnały z innej wiadomości tego samego typu (dowolnej implementacji
`<Msg>Reader`). Wewnętrznie: `o.MarshalFrame()` → `m.UnmarshalFrame(...)`. Zwraca `m` do łańcuchowania.

```go
snapshot := candb.NewPedals_JTSN_WORKS().CopyFrom(live)
```

### `(*<Msg>) Descriptor() *descriptor.Message`

Zwraca metadane wiadomości z DBC (nazwa, ID, DLC, nadawca, cykl, lista sygnałów). Opis
pól w [§9](#9-deskryptory-messages-nodes-database).

```go
desc := msg.Descriptor()
fmt.Println(desc.Name, desc.ID, desc.CycleTime, desc.SenderNode)
// → Pedals_JTSN_WORKS 65 100ms Pedals
```

### `(*<Msg>) String() string`

Czytelna reprezentacja: nazwy sygnałów, wartości fizyczne z jednostkami, nazwy enumów.
Implementuje `fmt.Stringer`, więc działa z `fmt.Println`, `%v`, `log.Println`.

```go
fmt.Println(candb.NewDashboard_Control().SetPRND(candb.Dashboard_Control_PRND_D))
// → {Absolute_Encoder: 540deg, PRND: D, Mode: Normal}
```

### Wiadomości bez sygnałów

Wiadomości typu `*_END`, `SafeState_Activ` itp. nie mają sygnałów. Generowane są dla nich te
same metody (oprócz getterów/setterów); służą do wysłania/rozpoznania samej ramki o danym ID.

```go
fmt.Println(candb.NewSafeState_Activ().Frame()) // → 001#0000000000000000
fmt.Println(candb.NewPedals_END().Frame())      // → 05F#   (DLC 0 w DBC)
```

---

## 5. Sygnały: typy, wartości fizyczne i surowe

### Jaki typ Go dostaje sygnał?

Generator wybiera typ **surowej** wartości na podstawie definicji sygnału w DBC:

| Sygnał w DBC | Typ surowy |
|---|---|
| ma tabelę wartości `VAL_` | własny typ `<Msg>_<Signal>` (patrz [§6](#6-typy-wyliczeniowe-sygnałów-msg_signal)) |
| długość 1 bit | `bool` |
| ≤ 8 bitów | `uint8` / `int8` (ze znakiem: `@1-`) |
| ≤ 16 bitów | `uint16` / `int16` |
| ≤ 32 bity | `uint32` / `int32` |
| ≤ 64 bity | `uint64` / `int64` |

### Sygnały „proste” — jedna para metod

Gdy sygnał nie ma skali, offsetu ani zawężonego zakresu, generowana jest tylko para:

```go
X() T          // np. ErrorCode() uint16
SetX(T) *<Msg> // np. SetErrorCode(uint16)
```

### Sygnały „fizyczne” — dwie pary metod

Gdy sygnał ma **skalę ≠ 1**, **offset ≠ 0** lub **zakres `[min|max]` węższy niż wynika z liczby bitów**,
generator tworzy dwie pary:

```go
X() float64            // wartość fizyczna:  raw * scale + offset, przycięta do [min, max]
SetX(float64) *<Msg>   // odwrotnie:         (clamp(v, min, max) - offset) / scale → raw
RawX() T               // wartość surowa z ramki
SetRawX(T) *<Msg>      // ustawienie surowej wartości (saturacja do zakresu bitowego)
```

Przykład — `Pedals_JTSN_WORKS.Steering`: `int16`, skala `0.1`, zakres `[-100|100]`, jednostka `mm`:

```go
p := candb.NewPedals_JTSN_WORKS().SetSteering(-12.3)
p.Steering()    // → -12.3   (float64, mm)
p.RawSteering() // → -123    (int16, to co leży w ramce)
```

Przykład — `SafeState_AccVal.AccVal_TrueVal`: `uint8`, skala `0.05`, zakres `[0|12]`, jednostka `g`:

```go
a := candb.NewSafeState_AccVal()
a.SetAccVal_TrueVal(10)  // raw 200, fizycznie 10
a.SetAccVal_TrueVal(20)  // przycięte do max: raw 240, fizycznie 12
a.SetAccVal_TrueVal(-1)  // przycięte do min: raw 0,   fizycznie 0
a.SetRawAccVal_TrueVal(250)
a.AccVal_TrueVal()       // → 12  (getter też przycina do [min, max]!)
a.RawAccVal_TrueVal()    // → 250
```

Jeśli potrzebujesz zobaczyć wartość dokładnie tak, jak przyszła z busa (np. do diagnostyki
czujnika, który wysyła wartość spoza zakresu), używaj `RawX()`.

Które sygnały są „fizyczne”, a które „proste”, widać w [katalogu](#14-załącznik-katalog-wiadomości)
(oznaczenie `float64 / Raw …`).

---

## 6. Typy wyliczeniowe sygnałów (`<Msg>_<Signal>`)

Sygnał, który w DBC ma tabelę wartości (`VAL_`), dostaje własny typ oparty o typ surowy
(`uint8` lub `bool`), zestaw stałych i metodę `String()`.

### Enum liczbowy

```go
// Wygenerowane (skrót):
type Dashboard_Control_PRND uint8
const (
    Dashboard_Control_PRND_P Dashboard_Control_PRND = 0
    Dashboard_Control_PRND_R Dashboard_Control_PRND = 1
    Dashboard_Control_PRND_N Dashboard_Control_PRND = 2
    Dashboard_Control_PRND_D Dashboard_Control_PRND = 3
)
func (v Dashboard_Control_PRND) String() string
```

Użycie:

```go
d := candb.NewDashboard_Control().SetPRND(candb.Dashboard_Control_PRND_D)

switch d.PRND() {
case candb.Dashboard_Control_PRND_D:
    // jazda do przodu
case candb.Dashboard_Control_PRND_R:
    // wsteczny
}

fmt.Println(d.PRND())        // → D
fmt.Println(uint8(d.PRND())) // → 3
```

Wartości spoza tabeli są dozwolone (np. gdy węzeł wyśle coś nieopisanego) — `String()` zwraca
wtedy postać `Typ(liczba)`:

```go
fmt.Println(candb.Dashboard_Control_PRND(9)) // → Dashboard_Control_PRND(9)
```

Ale setter przycina do zakresu bitowego — `PRND` ma 2 bity, więc `SetPRND(9)` zapisze `3` (`D`).

### Enum logiczny (sygnał 1-bitowy)

```go
type Dashboard_Control_Mode bool
const (
    Dashboard_Control_Mode_Normal  Dashboard_Control_Mode = false
    Dashboard_Control_Mode_Special Dashboard_Control_Mode = true
)
```

```go
l := candb.NewLightsFR_Status().Setheadlights(candb.LightsFR_Status_headlights_On)
if l.Headlights() == candb.LightsFR_Status_headlights_On { /* ... */ }
if bool(l.Headlights()) { /* to samo */ }
```

### Enum na sygnale fizycznym

Gdy sygnał z tabelą wartości jest jednocześnie „fizyczny” (np. ma zawężony zakres), enum trafia
do metod `Raw*`, a zwykły getter zwraca `float64`:

```go
// CoolingCabinManual.FanManual: zakres [0|100], wartości OFF=0, HALF=30, MORE_HALF=70, FULL=100
c := candb.NewCoolingCabinManual().SetRawFanManual(candb.CoolingCabinManual_FanManual_HALF)
c.FanManual()    // → 30   (float64)
c.RawFanManual() // → HALF (CoolingCabinManual_FanManual)

c.SetFanManual(55)
c.RawFanManual() // → CoolingCabinManual_FanManual(55) – wartość spoza tabeli, ale poprawna
```

Tak samo działają `RCD_STATIC_Charger{1,2,3}Comms.Control`.

---

## 7. Interfejsy `<Msg>Reader` i `<Msg>Writer`

Dla każdej wiadomości generowane są dwa interfejsy, które `*<Msg>` implementuje:

```go
type Pedals_JTSN_WORKSReader interface {
    can.FrameMarshaler          // MarshalFrame() (can.Frame, error)
    AccelPedal() float64
    RawAccelPedal() uint8
    // … wszystkie gettery
}

type Pedals_JTSN_WORKSWriter interface {
    CopyFrom(Pedals_JTSN_WORKSReader) *Pedals_JTSN_WORKS
    SetAccelPedal(float64) *Pedals_JTSN_WORKS
    SetRawAccelPedal(uint8) *Pedals_JTSN_WORKS
    // … wszystkie settery
}
```

Po co: żeby funkcje deklarowały, czy wiadomość tylko czytają, czy ją modyfikują, i żeby
dało się podstawić własną implementację w testach.

```go
type PedalState struct{ Accel, Steering float64 }

// Funkcja, która tylko czyta – nie może przypadkiem zmienić wiadomości
func pedalState(r candb.Pedals_JTSN_WORKSReader) PedalState {
    return PedalState{Accel: r.AccelPedal(), Steering: r.Steering()}
}

// Funkcja, która tylko wypełnia
func fillDashboard(w candb.Dashboard_ControlWriter, gear candb.Dashboard_Control_PRND) {
    w.SetPRND(gear)
}
```

Uwaga: settery w `Writer` zwracają konkretny typ `*<Msg>`, nie interfejs.

---

## 8. Interfejsy z biblioteki einride

Każda `*<Msg>` spełnia interfejsy z biblioteki, dzięki czemu można je traktować jednolicie:

| Interfejs | Pakiet | Metody | Do czego |
|---|---|---|---|
| `can.FrameMarshaler` | `go.einride.tech/can` | `MarshalFrame()` | wysyłanie przez `socketcan.Transmitter` |
| `can.FrameUnmarshaler` | `go.einride.tech/can` | `UnmarshalFrame(f)` | dekodowanie |
| `can.Message` | `go.einride.tech/can` | oba powyższe | |
| `generated.Message` | `go.einride.tech/can/pkg/generated` | `can.Message` + `String()`, `Descriptor()`, `Reset()`, `Frame()` | wspólny typ wszystkich wygenerowanych wiadomości |

`generated.Message` to typ zwracany przez `Messages().UnmarshalFrame(...)`. Pozwala pisać kod
działający dla dowolnej wiadomości:

```go
func logAny(m generated.Message) {
    d := m.Descriptor()
    log.Printf("[%s 0x%X od %s] %v", d.Name, d.ID, d.SenderNode, m)
}
```

---

## 9. Deskryptory: `Messages()`, `Nodes()`, `Database()`

Deskryptory to **dane** opisujące DBC (wczytane w czasie kompilacji — plik `.dbc` nie jest
potrzebny w runtime). Są współdzielone globalnie; **nie modyfikuj ich**.

### `Messages() *MessagesDescriptor`

Struktura z polem dla każdej wiadomości:

```go
type MessagesDescriptor struct {
    Pedals_STATIC_EnginesNMT *Pedals_STATIC_EnginesNMTDescriptor
    SafeState_Activ          *SafeState_ActivDescriptor
    // … 117 pól
}
```

#### `(*MessagesDescriptor) UnmarshalFrame(f can.Frame) (generated.Message, error)`

Główny dekoder dla bridge'a: na podstawie `f.ID` wybiera typ wiadomości, dekoduje ramkę i zwraca
wskaźnik na nową strukturę (np. `*Pedals_JTSN_WORKS`) jako `generated.Message`. Konkretny typ
wyciąga się przez type switch.

```go
m, err := candb.Messages().UnmarshalFrame(frame)
if err != nil {
    // nieznane ID:  "unmarshal CAN_DB frame: ID not in database: 2047"
    // złe DLC itp.: "unmarshal CAN_DB frame: unmarshal X: expects length …"
    return
}
switch m := m.(type) {
case *candb.Pedals_JTSN_WORKS:
    handlePedals(m)
case *candb.Dashboard_Control:
    handleDashboard(m)
default:
    log.Println("nieobsługiwana:", m.Descriptor().Name)
}
```

Każde wywołanie alokuje nową strukturę. Jeśli to problem przy dużym ruchu, rozpoznaj ID samodzielnie
(np. przez `Messages().X.ID`) i dekoduj do własnej, ponownie używanej struktury `X.UnmarshalFrame`.

#### `(*MessagesDescriptor) Database() *descriptor.Database`

Zwraca całą bazę DBC. Przydaje się do iteracji po wszystkich wiadomościach albo wyszukiwania
„po nazwie/ID” w runtime (np. przy generycznym mapowaniu na MQTT/protobuf).

```go
db := candb.Messages().Database()
db.Name()                    // → "CAN_DB"
len(db.Messages)             // → 117
len(db.Nodes)                // → 30

dm, ok := db.Message(0x41)               // *descriptor.Message po ID
sig, ok := db.Signal(0x41, "Steering")   // *descriptor.Signal po ID i nazwie
node, ok := db.Node("Pedals")            // *descriptor.Node po nazwie

// Odczyt sygnału bez znajomości typu wygenerowanego (dynamicznie):
sig.UnmarshalPhysical(frame.Data) // → -12.3
```

### `<Msg>Descriptor` — deskryptor pojedynczej wiadomości

```go
type Pedals_JTSN_WORKSDescriptor struct {
    *descriptor.Message            // osadzone – pola Message dostępne bezpośrednio
    BrakesLinear *descriptor.Signal
    BrakesHall   *descriptor.Signal
    AccelPedal   *descriptor.Signal
    Steering     *descriptor.Signal
}
```

```go
md := candb.Messages().Pedals_JTSN_WORKS
md.ID         // → 65 (0x41)
md.Name       // → "Pedals_JTSN_WORKS"
md.Length     // → 5   (DLC)
md.IsExtended // → false
md.SenderNode // → "Pedals"
md.CycleTime  // → 100ms (z atrybutu GenMsgCycleTime; 0 gdy brak)

st := md.Steering
st.Start, st.Length       // → 24 16   (bit startowy, długość w bitach)
st.Scale, st.Offset       // → 0.1 0
st.Min, st.Max, st.Unit   // → -100 100 "mm"
st.IsSigned, st.IsBigEndian
st.Description            // komentarz CM_ SG_ z DBC
st.ValueDescriptions      // tabela VAL_ (nil gdy brak)
st.ReceiverNodes          // odbiorcy z DBC
```

Najważniejsze pola i metody `descriptor.Message` / `descriptor.Signal`:

| `descriptor.Message` | Znaczenie |
|---|---|
| `Name`, `ID`, `IsExtended`, `Length` | identyfikacja ramki |
| `SenderNode` | nadawca (`"Vector__XXX"` = brak w DBC) |
| `CycleTime`, `DelayTime`, `SendType` | atrybuty czasowe z DBC |
| `Description` | komentarz `CM_ BO_` |
| `Signals` | lista `*descriptor.Signal` |

| `descriptor.Signal` | Znaczenie |
|---|---|
| `ToPhysical(raw)`, `FromPhysical(phys)` | przeliczenia raw ↔ fizyczna (z przycięciem) |
| `UnmarshalPhysical(data)`, `UnmarshalUnsigned/Signed/Bool(data)` | odczyt z surowych bajtów |
| `MarshalUnsigned/Signed/Bool(&data, v)` | zapis do surowych bajtów |
| `ValueDescription(v)` | nazwa wartości z tabeli `VAL_` |
| `MaxUnsigned()`, `MinSigned()`, `MaxSigned()` | zakres bitowy |

### `Nodes() *NodesDescriptor`

Lista węzłów z sekcji `BU_` jako `*descriptor.Node` (pola `Name`, `Description`).
Pakiet nie generuje dla nich żadnej logiki (patrz [§10](#10-czego-pakiet-nie-generuje)).

```go
candb.Nodes().Pedals.Name // → "Pedals"
```

---

## 10. Czego pakiet NIE generuje

- **Kodu węzłów** (`<Node>_Node` z `Tx()`, `Rx()`, `Run(ctx)`, okresowym nadawaniem przez
  `canrunner`). `cantool` generuje go tylko wtedy, gdy w DBC choć jedna wiadomość ma atrybut
  `GenMsgSendType`. W `CAN_DB.dbc` go nie ma, więc importy `canrunner`, `socketcan`, `candebug`
  w pliku są martwe (zostawione jako `_ = …`). Okresowe nadawanie trzeba zrobić samodzielnie
  (np. `time.Ticker` + `Transmitter.TransmitMessage`), korzystając z `Descriptor().CycleTime`.
- **Obsługi multipleksacji** — w obecnym DBC nie ma sygnałów multipleksowanych.
- **Sygnałów zmiennoprzecinkowych IEEE** (`float32`) — w DBC ich nie ma.
- **Synchronizacji** — struktury wiadomości nie są bezpieczne wątkowo. Przy współdzieleniu między
  goroutine'ami trzeba je chronić mutexem albo kopiować (`CopyFrom`).
- **Wartości startowych** (`GenSigStartValue`) — `Reset()` zawsze zeruje surowe wartości.

---

## 11. Przykład end-to-end: SocketCAN

Odbiór wszystkich ramek z `vcan0`, dekodowanie, wysłanie jednej wiadomości i podgląd ostatnich
wartości przez HTTP (`candebug`):

```go
package main

import (
    "context"
    "log"
    "net/http"
    "sync"

    "go.einride.tech/can/pkg/candebug"
    "go.einride.tech/can/pkg/generated"
    "go.einride.tech/can/pkg/socketcan"

    candb "can-bridge/generated"
)

func main() {
    ctx := context.Background()

    conn, err := socketcan.DialContext(ctx, "can", "vcan0")
    if err != nil {
        log.Fatal(err)
    }
    defer conn.Close()

    // Nadawanie: każda wygenerowana wiadomość jest can.Message
    tx := socketcan.NewTransmitter(conn)
    msg := candb.NewDashboard_Control().
        SetPRND(candb.Dashboard_Control_PRND_D).
        SetMode(candb.Dashboard_Control_Mode_Normal)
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
        m, err := candb.Messages().UnmarshalFrame(rx.Frame())
        if err != nil {
            continue // ramka spoza DBC albo z innym DLC
        }
        mu.Lock()
        last[m.Descriptor().ID] = m
        mu.Unlock()

        switch m := m.(type) {
        case *candb.Pedals_JTSN_WORKS:
            log.Printf("gaz: %.0f%%, skręt: %.1f mm", m.AccelPedal(), m.Steering())
        case *candb.BMSMaster_MasterVoltCurrTemp:
            log.Printf("pakiet: %.2f V", m.BMSMaster_MasterBatteryVoltage())
        default:
            log.Println(m.Descriptor().Name, m)
        }
    }
    if err := rx.Err(); err != nil {
        log.Fatal(err)
    }
}
```

Do testów bez sprzętu: `sudo ip link add dev vcan0 type vcan && sudo ip link set up vcan0`,
a ramki można wstrzykiwać przez `cansend vcan0 041#00002A85FF`.

---

## 12. Pułapki

1. **`SetX(float64)` obcina, a nie zaokrągla.** Wynik dzielenia przez skalę jest rzutowany na
   liczbę całkowitą, a błędy zmiennoprzecinkowe robią resztę:

   ```go
   a.SetAccVal_TrueVal(0.15) // skala 0.05 → raw 2 (fizycznie 0.10), a nie 3!
   a.SetAccVal_TrueVal(0.3)  // → raw 5 (0.25), a nie 6
   p.SetAccelPedal(42.5)     // skala 1 → raw 42
   ```

   Gdy precyzja ma znaczenie, licz raw samodzielnie:

   ```go
   sig := candb.Messages().SafeState_AccVal.AccVal_TrueVal
   a.SetRawAccVal_TrueVal(uint8(math.Round((v - sig.Offset) / sig.Scale)))
   ```

2. **Gettery fizyczne przycinają do `[min, max]` z DBC.** Wartość spoza zakresu przysłana przez
   węzeł będzie wyglądała na skrajną. Prawdziwą wartość daje `RawX()`.

3. **Settery nigdy nie zwracają błędu** — za duże wartości są po cichu saturowane
   (`SetPRND(9)` → `D`).

4. **`UnmarshalFrame` jest ścisły co do DLC.** Węzeł wysyłający ramkę krótszą/dłuższą niż w DBC
   zostanie odrzucony. Np. `Pedals_END` ma w DBC DLC 0, a `LightsFR_Status` DLC 1.

5. **Niesymetryczne nazwy dla sygnałów z małej litery:** `Headlights()` vs `Setheadlights()`.

6. **`CopyFrom` ignoruje błędy** — jeśli źródło jest niepoprawną implementacją `Reader`,
   kopia po cichu się nie uda.

7. **`Messages().UnmarshalFrame` zwraca nowy wskaźnik przy każdym wywołaniu** — można go bezpiecznie
   przechowywać (np. w mapie „ostatnich wartości”), ale to alokacja na ramkę.

8. **Plik jest generowany** — nie edytuj go ręcznie. Po zmianie DBC uruchom
   [`scripts/generate.sh`](../../scripts/generate.sh).

---

## 13. Znane problemy w obecnym DBC

Stan na moment pisania dokumentu:

1. **Pakiet się nie kompiluje.** W sekcji `BU_` pliku `CAN_DB.dbc` węzły `CoolingLeft`,
   `CoolingRight`, `CoolingBack`, `CoolingMotor` występują dwukrotnie, więc generator tworzy
   zduplikowane pola w `NodesDescriptor`:

   ```
   generated/CAN_DB.dbc.go:17509:2: CoolingBack redeclared
   ```

   Rozwiązanie: usunąć duplikaty z linii `BU_:` w DBC i wygenerować kod ponownie.

2. **`Dashboard_Control.Absolute_Encoder` zawsze zwraca 540°.** W DBC:
   `SG_ Absolute_Encoder : 0|14@1+ (0.06591796875,540) [-540|540] "deg"`. Przy offsecie `+540`
   najmniejsza możliwa wartość fizyczna to 540, a zakres przycina wszystko do `max = 540`.
   Najpewniej offset powinien wynosić `-540` (wtedy 14 bitów × 0.0659° pokrywa zakres −540…+540°).
   Do czasu poprawki używaj `RawAbsolute_Encoder()`.

---

## 14. Załącznik: katalog wiadomości

Wygenerowany z `Messages().Database()`. Legenda typów sygnałów:

- `uint8`, `uint16`, `bool`… — sygnał prosty: tylko `X()` / `SetX()` z tym typem.
- `float64 / Raw T [jednostka]` — sygnał fizyczny: `X()` zwraca `float64`, `RawX()` zwraca `T`.
- `enum` — własny typ `<Msg>_<Signal>` ze stałymi.
- Nadawca `Vector__XXX` — w DBC brak nadawcy.

| Wiadomość | ID | Ramka | DLC | Nadawca | Cykl | Sygnały |
|---|---|---|---|---|---|---|
| `Pedals_STATIC_EnginesNMT` | 0x0 | std | 2 | Pedals | — | `NMT_Command` (uint8)<br>`NodeID` (uint8) |
| `SafeState_Activ` | 0x1 | std | 8 | — (`Vector__XXX`) | — | — (brak sygnałów) |
| `SafeState_AccVal` | 0x2 | std | 8 | SafeState | 10s | `AccVal_TrueVal` (float64 / Raw uint8 [g]) |
| `SafeState_NODE` | 0x3 | std | 8 | SafeState | 5s | `ErrorCode` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `CoolingCabinManual` | 0xD | std | 8 | — (`Vector__XXX`) | — | `FanManual` (float64 / Raw enum) |
| `SafeState_SyncTick` | 0x1E | std | 8 | SafeState | 10s | `SyncTick` (uint32) |
| `SafeState_END` | 0x1F | std | 8 | SafeState | — | — (brak sygnałów) |
| `Pedals_NODE` | 0x40 | std | 8 | Pedals | 5s | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `Pedals_JTSN_WORKS` | 0x41 | std | 5 | Pedals | 100ms | `BrakesLinear` (float64 / Raw uint8 [%])<br>`BrakesHall` (float64 / Raw uint8 [%])<br>`AccelPedal` (float64 / Raw uint8 [%])<br>`Steering` (float64 / Raw int16 [mm]) |
| `Pedals_END` | 0x5F | std | 0 | Pedals | — | — (brak sygnałów) |
| `BMSMaster_NODE` | 0x80 | std | 8 | BMSMaster | 5s | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `BMSMaster_MasterVoltCurrTemp` | 0x82 | std | 6 | BMSMaster | 500ms | `BMSMaster_MasterBatteryVoltage` (float64 / Raw uint16 [V])<br>`BMSMaster_MasterBatteryCurrent` (float64 / Raw int16 [A])<br>`BMSMaster_MasterBatteryTemperature` (float64 / Raw uint16 [C]) |
| `BMSMaster_PCBsTherm1Temp` | 0x83 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm1Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm1Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm2Temp` | 0x84 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm2Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm2Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm3Temp` | 0x85 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm3Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm3Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm4Temp` | 0x86 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm4Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm4Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm5Temp` | 0x87 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm5Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm5Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm6Temp` | 0x88 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm6Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm6Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm7Temp` | 0x89 | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm7Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm7Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm8Temp` | 0x8A | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm8Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm8Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_PCBsTherm9Temp` | 0x8B | std | 7 | BMSMaster | 1s | `BMSMaster_PCB1Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB2Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB3Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB4Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB5Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB6Therm9Temp` (float64 / Raw uint8 [C])<br>`BMSMaster_PCB7Therm9Temp` (float64 / Raw uint8 [C]) |
| `BMSMaster_JK_Pack` | 0x8C | std | 8 | BMSMaster | 1s | `BMSMaster_JK_PackVoltage` (float64 / Raw uint16 [V])<br>`BMSMaster_JK_PackCurrent` (float64 / Raw int16 [A])<br>`BMSMaster_JK_SOC` (float64 / Raw uint8 [%])<br>`BMSMaster_JK_SOH` (float64 / Raw uint8 [%])<br>`BMSMaster_JK_StatusFlags` (uint8)<br>`BMSMaster_JK_ModeFlags` (uint8) |
| `BMSMaster_JK_Cells_1_4` | 0x8D | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cell1_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell2_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell3_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell4_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Cells_5_8` | 0x8E | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cell5_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell6_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell7_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell8_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Cells_9_12` | 0x8F | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cell9_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell10_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell11_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell12_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Cells_13_16` | 0x90 | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cell13_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell14_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell15_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell16_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Cells_17_20` | 0x91 | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cell17_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell18_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell19_mV` (float64 / Raw uint16 [mV])<br>`BMSMaster_JK_Cell20_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Cells_21` | 0x92 | std | 2 | BMSMaster | 1s | `BMSMaster_JK_Cell21_mV` (float64 / Raw uint16 [mV]) |
| `BMSMaster_JK_Temp` | 0x93 | std | 8 | BMSMaster | 1s | `BMSMaster_JK_InternalTemp` (float64 / Raw int8 [C])<br>`BMSMaster_JK_ContactorTemp` (float64 / Raw int8 [C])<br>`BMSMaster_JK_ControlBowlTemp` (float64 / Raw int8 [C]) |
| `BMSMaster_JK_CycleStats` | 0x94 | std | 8 | BMSMaster | 1s | `BMSMaster_JK_Cycles` (uint16)<br>`BMSMaster_JK_CellCount` (float64 / Raw uint8) |
| `BMSMaster_END` | 0x9F | std | 8 | BMSMaster | 1s | — (brak sygnałów) |
| `EngineLeft_STATIC_EMCY` | 0xA6 | std | 8 | EngineLeft | — | `LeftMotorErrorMsg` (uint8) |
| `EngineRight_STATIC_EMCY` | 0xA7 | std | 8 | EngineRight | — | `RightMotorErrorMsg` (uint8) |
| `RCD_STATIC_NODE` | 0xC0 | std | 8 | RCD | 2s | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Sprecific_Data` (uint64) |
| `RCD_Status` | 0xC1 | std | 8 | RCD | 1s | `ChargingPortStatus` (enum) |
| `RCD_STATIC_END` | 0xDF | std | 8 | RCD | — | — (brak sygnałów) |
| `EngineLeft_STATIC_TPDO1` | 0x1A6 | std | 8 | EngineLeft | — | `LeftMotorRPM` (float64 / Raw int16 [rpm])<br>`LeftMotorCurrent` (float64 / Raw int16 [A])<br>`LeftMotorVoltage` (float64 / Raw uint16 [V])<br>`LeftMotorTorque` (float64 / Raw int16 [Nm]) |
| `EngineRight_STATIC_TPDO1` | 0x1A7 | std | 8 | EngineRight | — | `RightMotorRPM` (float64 / Raw int16 [rpm])<br>`RightMotorCurrent` (float64 / Raw int16 [A])<br>`RightMotorVoltage` (float64 / Raw uint16 [V])<br>`RightMotorTorque` (float64 / Raw int16 [Nm]) |
| `JETSON_STATIC_NODE` | 0x200 | std | 8 | JETSON | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `JETSON_STATIC_ChildMode` | 0x201 | std | 1 | JETSON | — | `ThrottleLimiter` (float64 / Raw uint8) |
| `JETSON_STATIC_PedalSensitivity` | 0x202 | std | 2 | JETSON | — | `Function_Z` (float64 / Raw uint16) |
| `JETSON_STATIC_TorqueVectoring` | 0x203 | std | 1 | JETSON | — | `TorqueVectoringGain` (float64 / Raw uint8 [%]) |
| `JETSON_STATIC_END` | 0x21F | std | 8 | JETSON | — | — (brak sygnałów) |
| `JETSON_STATIC_EngineLeft_RPDO1` | 0x226 | std | 8 | JETSON | — | `LeftMotorThrottleComand` (int16) |
| `JETSON_STATIC_EngineRight_RPDO1` | 0x227 | std | 8 | JETSON | — | `RightMotorThrottleComand` (int16) |
| `EngineLeft_STATIC_TPDO2` | 0x2A6 | std | 8 | EngineLeft | — | `LeftMotorControllerTemp` (float64 / Raw int16 [C])<br>`LeftMotorContactorState` (float64 / Raw uint8)<br>`LeftMotorEMBrakeState` (float64 / Raw uint8) |
| `EngineRight_STATIC_TPDO2` | 0x2A7 | std | 8 | EngineRight | — | `RightMotorControllerTemp` (float64 / Raw int16 [C])<br>`RightMotorContactorState` (float64 / Raw uint8)<br>`RightMotorEMBrakeState` (float64 / Raw uint8) |
| `SmallBMS_NODE` | 0x360 | std | 8 | SmallBMS | — | — (brak sygnałów) |
| `SmallBMS_END` | 0x37F | std | 8 | SmallBMS | — | — (brak sygnałów) |
| `Dashboard_NODE` | 0x3E0 | std | 8 | Dashboard | 5s | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `Dashboard_Control` | 0x3E1 | std | 8 | Dashboard | 100ms | `Absolute_Encoder` (float64 / Raw uint16 [deg])<br>`PRND` (enum)<br>`Mode` (enum) |
| `Dashboard_Lights` | 0x3E2 | std | 1 | Dashboard | — | `Headlights` (enum)<br>`TurnSignal_Left` (enum)<br>`TurnSignal_Right` (enum)<br>`Emergency` (enum) |
| `Dashboard_Wipers` | 0x3E3 | std | 1 | Dashboard | — | `Status` (enum) |
| `Dashboard_CC` | 0x3E4 | std | 0 | Dashboard | — | — (brak sygnałów) |
| `Dashboard_END` | 0x3FF | std | 0 | Dashboard | — | — (brak sygnałów) |
| `MPPT_NODE` | 0x460 | std | 8 | MPPT | — | — (brak sygnałów) |
| `MPPT_END` | 0x47F | std | 8 | MPPT | — | — (brak sygnałów) |
| `CoolingBack_NODE` | 0x4E0 | std | 8 | CoolingBack | — | `ErrorCode` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `CoolingBack_Fan` | 0x4E1 | std | 2 | CoolingBack | — | `SpeedF1` (float64 / Raw uint8)<br>`SpeedF2` (float64 / Raw uint8) |
| `CoolingBack_END` | 0x4FF | std | 0 | CoolingBack | — | — (brak sygnałów) |
| `CoolingLeft_NODE` | 0x500 | std | 8 | CoolingLeft | — | `ErrorCode` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `CoolingLeft_Sensor` | 0x501 | std | 4 | CoolingLeft | — | `Sensor_Temp` (float64 / Raw int16 [C])<br>`Sensor_RH` (float64 / Raw uint16) |
| `CoolingLeft_Fan` | 0x502 | std | 2 | CoolingLeft | — | `SpeedF1` (float64 / Raw uint8)<br>`SpeedF2` (float64 / Raw uint8) |
| `CoolingLeft_Serwo` | 0x503 | std | 2 | CoolingLeft | — | `PosSerwo1` (float64 / Raw uint8)<br>`PosSerwo2` (float64 / Raw uint8) |
| `CoolingLeft_END` | 0x51F | std | 0 | CoolingLeft | — | — (brak sygnałów) |
| `CoolingRight_NODE` | 0x520 | std | 8 | CoolingRight | — | `ErrorCode` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `CoolingRight_Sensor` | 0x521 | std | 4 | CoolingRight | — | `Sensor_Temp` (float64 / Raw int16 [C])<br>`Sensor_RH` (float64 / Raw uint16) |
| `CoolingRight_Fan` | 0x522 | std | 2 | CoolingRight | — | `SpeedF1` (float64 / Raw uint8)<br>`SpeedF2` (float64 / Raw uint8) |
| `CoolingRight_Serwo` | 0x523 | std | 2 | CoolingRight | — | `PosSerwo1` (float64 / Raw uint8)<br>`PosSerwo2` (float64 / Raw uint8) |
| `CoolingRight_END` | 0x53F | std | 0 | CoolingRight | — | — (brak sygnałów) |
| `CoolingMotor_NODE` | 0x540 | std | 8 | CoolingMotor | — | `ErrorCode` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `CoolingMotor_Sensor` | 0x541 | std | 4 | CoolingMotor | — | `Sensor_Temp` (float64 / Raw int16 [C])<br>`Sensor_RH` (float64 / Raw uint16) |
| `CoolingMotor_Fan` | 0x542 | std | 2 | CoolingMotor | — | `SpeedF1` (float64 / Raw uint8)<br>`SpeedF2` (float64 / Raw uint8) |
| `CoolingMotor_Serwo` | 0x543 | std | 2 | CoolingMotor | — | `PosSerwo1` (float64 / Raw uint8)<br>`PosSerwo2` (float64 / Raw uint8) |
| `CoolingMotor_END` | 0x55F | std | 0 | CoolingMotor | — | — (brak sygnałów) |
| `LowVoltConverter_NODE` | 0x5C0 | std | 8 | Converter | — | — (brak sygnałów) |
| `LowVoltConverter_END` | 0x5DF | std | 8 | Converter | — | — (brak sygnałów) |
| `SensorFR_NODE` | 0x640 | std | 8 | SensorFR | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `SensorFR_Wheel_Speed` | 0x641 | std | 2 | SensorFR | — | `SensorFR_Wheel_Speed` (float64 / Raw uint16 [m/s]) |
| `SensorFR_Suspension` | 0x642 | std | 2 | SensorFR | — | `SensorFR_Suspension` (float64 / Raw int16 [mm]) |
| `SensorFR_Door_Sensor` | 0x643 | std | 1 | SensorFR | — | `SensorFR_Door_Sensor` (bool) |
| `SensorFR_END` | 0x65F | std | 8 | SensorFR | — | — (brak sygnałów) |
| `SensorFL_NODE` | 0x660 | std | 8 | SensorFL | — | `Erro_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `SensorFL_Wheel_Speed` | 0x661 | std | 2 | SensorFL | — | `SensorFL_Wheel_Speed` (float64 / Raw uint16 [m/s]) |
| `SensorFL_Suspension` | 0x662 | std | 2 | SensorFL | — | `SensorFL_Suspension` (float64 / Raw int16 [mm]) |
| `SensorFL_Door_Sensor` | 0x663 | std | 1 | SensorFL | — | `SensorFL_Door_Sensor` (bool) |
| `SensorFL_END` | 0x675 | std | 8 | SensorFL | — | — (brak sygnałów) |
| `SensorRR_NODE` | 0x680 | std | 8 | SensorRR | — | `Erro_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `SensorRR_Wheel_Speed` | 0x681 | std | 2 | SensorRR | — | `SensorRR_Wheel_Speed` (float64 / Raw uint16 [m/s]) |
| `SensorRR_Suspension` | 0x682 | std | 2 | SensorRR | — | `SensorRR_Suspension` (float64 / Raw int16 [mm]) |
| `SensorRR_Door_Sensor` | 0x683 | std | 1 | SensorRR | — | `SensorRR_Door_Sensor` (bool) |
| `SensorRR_END` | 0x69F | std | 8 | SensorRR | — | — (brak sygnałów) |
| `SensorRL_NODE` | 0x6A0 | std | 8 | SensorRL | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Sprecific_Data` (uint64) |
| `SensorRL_Wheel_Speed` | 0x6A1 | std | 2 | SensorRL | — | `SensorRL_Wheel_Speed` (float64 / Raw uint16 [m/s]) |
| `SensorRL_Suspension` | 0x6A2 | std | 2 | SensorRL | — | `SensorRL_Suspension` (float64 / Raw int16 [m/s]) |
| `SensorRL_Door_Sensor` | 0x6A3 | std | 1 | SensorRL | — | `SensorRL_Door_Sensor` (bool) |
| `SensorRL_END` | 0x6BF | std | 8 | SensorRL | — | — (brak sygnałów) |
| `EngineLeft_STATIC_NMT` | 0x726 | std | 1 | EngineLeft | — | `LeftMotorNMTState` (enum) |
| `EngineRight_STATIC_NMT` | 0x727 | std | 1 | EngineRight | — | `RightMotorNMTState` (enum) |
| `LightsFR_NODE` | 0x740 | std | 8 | LightsFR | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `LightsFR_Status` | 0x741 | std | 1 | LightsFR | — | `smallLens1` (enum)<br>`smallLens2` (enum)<br>`direction` (enum)<br>`day` (enum)<br>`sideDirection` (enum)<br>`headlights` (enum)<br>`highBeams` (enum) |
| `LightsFR_END` | 0x75F | std | 8 | LightsFR | — | — (brak sygnałów) |
| `LightsFL_NODE` | 0x760 | std | 8 | LightsFL | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `LightsFL_Status` | 0x761 | std | 1 | LightsFL | — | `smallLens1` (enum)<br>`smallLens2` (enum)<br>`direction` (enum)<br>`day` (enum)<br>`sideDirection` (enum)<br>`headlights` (enum)<br>`highBeams` (enum) |
| `LightsFL_END` | 0x77F | std | 8 | LightsFL | — | — (brak sygnałów) |
| `LightsRR_NODE` | 0x780 | std | 8 | LightsRR | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `LightsRR_Status` | 0x781 | std | 1 | LightsRR | — | `reverse` (enum)<br>`sideStop` (enum)<br>`direction` (enum)<br>`positionCircles` (enum)<br>`safeState` (enum)<br>`middleStop` (enum)<br>`positionSide` (enum) |
| `LightsRR_END` | 0x79F | std | 8 | LightsRR | — | — (brak sygnałów) |
| `LightsRL_NODE` | 0x7A0 | std | 8 | LightsRL | — | `Error_Code` (uint16)<br>`Reserved` (uint8)<br>`Severity` (uint8)<br>`Node_Execution_Halted` (bool)<br>`Error_Specific_Data` (uint64) |
| `LightsRL_Status` | 0x7A1 | std | 1 | LightsRL | — | `reverse` (enum)<br>`sideStop` (enum)<br>`direction` (enum)<br>`positionCircles` (enum)<br>`safeState` (enum)<br>`positionWhole` (enum)<br>`positionSide` (enum) |
| `LightsRL_END` | 0x7BF | std | 8 | LightsRL | — | — (brak sygnałów) |
| `RCD_STATIC_Charger1Comms` | 0x1806E5F4 | **ext** | 8 | RCD | 1s | `MaxChargVolt` (float64 / Raw uint16 [V])<br>`MaxChargCurr` (float64 / Raw uint16 [A])<br>`Control` (float64 / Raw enum) |
| `RCD_STATIC_Charger2Comms` | 0x1806E7F4 | **ext** | 8 | RCD | 1s | `MaxChargVolt` (float64 / Raw uint16 [V])<br>`MaxChargCurr` (float64 / Raw uint16 [A])<br>`Control` (float64 / Raw enum) |
| `RCD_STATIC_Charger3Comms` | 0x1806E8F4 | **ext** | 8 | RCD | 1s | `MaxChargVolt` (float64 / Raw uint16 [V])<br>`MaxChargCurr` (float64 / Raw uint16 [A])<br>`Control` (float64 / Raw enum) |
| `Charger1_STATIC_OUT` | 0x18FF50E5 | **ext** | 8 | Charger1 | — | `Charger1OutputVoltage` (float64 / Raw uint16 [V])<br>`Charger1OutputCurrent` (float64 / Raw uint16 [A])<br>`Charger1HardwareFailure` (enum)<br>`Charger1Temperature` (enum)<br>`Charger1InputVoltage` (enum)<br>`Charger1StaringState` (enum)<br>`Charger1CommunicationState` (enum) |
| `Charger2_STATIC_OUT` | 0x18FF50E7 | **ext** | 8 | Charger2 | — | `Charger2OutputVoltage` (float64 / Raw uint16 [V])<br>`Charger2OutputCurrent` (float64 / Raw uint16 [A])<br>`Charger2HardwareFailure` (enum)<br>`Charger2Temperature` (enum)<br>`Charger2InputVoltage` (enum)<br>`Charger2StaringState` (enum)<br>`Charger2CommunicationState` (enum) |
| `Charger3_STATIC_OUT` | 0x18FF50E8 | **ext** | 8 | Charger3 | — | `Charger3OutputVoltage` (float64 / Raw uint16 [V])<br>`Charger3OutputCurrent` (float64 / Raw uint16 [A])<br>`Charger3HardwareFailure` (enum)<br>`Charger3Temperature` (enum)<br>`Charger3InputVoltage` (enum)<br>`Charger3StaringState` (enum)<br>`Charger3CommunicationState` (enum) |
