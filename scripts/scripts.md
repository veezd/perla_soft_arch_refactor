# Skrypty monorepo

Skrypty do obsługi monorepo: konfiguracja, aktualizacja, generowanie kodu, budowanie i uruchamianie serwisów. Wszystkie uruchamia się z dowolnego miejsca, np. `scripts/setup.sh`, bo same ustalają katalog główny repo.

## Wymagania

`bash`, `git`, `go`, `buf`, `uv`, `ip` (iproute2) oraz **[mikefarah/yq](https://github.com/mikefarah/yq) v4** (Arch: `go-yq`). Uwaga: pythonowy `yq` z pip to inne narzędzie i nie zadziała. Brakujące narzędzia pokaże `scripts/check.sh --deps-only`.

## Konfiguracja: `perla.yaml`

Skrypty czytają ustawienia z `perla.yaml` w katalogu głównym:

| Klucz | Znaczenie |
|-------|-----------|
| `can_db.repo` | Repo z plikami DBC, klonowane do `can-db/` |
| `can_db.ref` | Gałąź, tag lub commit tego repo |
| `can_db.main_dbc` | Główny plik DBC, z którego generowany jest kod i który czytają narzędzia |
| `can.interface` | Interfejs CAN, np. `vcan0` (wirtualny) albo `can0` (prawdziwy adapter) |
| `can.bitrate` | Bitrate, używany tylko dla prawdziwego adaptera |
| `external` | Lista zewnętrznych repo (`name`, `kind: tool\|service`, `repo`, `ref`) |
| `mosquitto.pitstop_addr` | Adres `host:port` brokera pitstopu, używany tylko przez `mosquitto.sh` (puste = `install` odmawia; ustaw w `perla.local.yaml`) |
| `endpoints.<serwis>` | Adres `host:port`, na którym nasłuchuje serwer gRPC (`can-bridge`, `vehicle-state`, `health-monitor`). Trafia do `-addr` samego serwera i do adresów wszystkich jego klientów (`@ADDR_<SERWIS>@`). Porty muszą być unikalne |
| `paths.<klucz>` | Katalogi danych współdzielone przez serwisy: `data_dir`, `logs_dir`, `archive_dir`, `state_dir` (`@PATH_<KLUCZ>@`, ścieżki absolutne pod `/var/lib/perla`) |
| `jobs.<serwis>` | Okres zadania okresowego (timer systemd), np. `data-archiver: 4h`. Trafia do timera (`@JOB_PERIOD@`) i do `-periodic` health-monitora (`@PERIODIC_JOBS@`) |
| `defaults.<klucz>` | Wartość domyślna dla `services.<nazwa>.<klucz>` we wszystkich serwisach, np. `log_level` |
| `services.<nazwa>.<klucz>` | Ustawienia jednego serwisu, wstawiane do jego szablonu jako `@CFG_<KLUCZ>@` przy `services.sh install`; wygrywają z `defaults` |

Repo z `external` trafiają do `tools/<name>_ext` albo `services/<name>_ext` i są ignorowane przez gita. Skrypty tylko je klonują, niczego w nich nie budują.

**Ustawienia lokalne:** utwórz `perla.local.yaml` (ignorowany przez gita) i wpisz tylko klucze, które chcesz zmienić:

```yaml
can:
  interface: can0
endpoints:
  can-bridge: localhost:50061   # serwer i wszyscy jego klienci przechodzą na nowy port
services:
  vehicle-state:
    log_level: debug            # tylko ten serwis, reszta zostaje przy defaults.log_level
```

Zwykłe wartości są podmieniane pojedynczo. **Listy, np. `external`, są zastępowane w całości.**

## Kiedy co uruchomić

| Sytuacja | Polecenie |
|----------|-----------|
| Pierwsze sklonowanie repo | `scripts/setup.sh` |
| Codzienne odświeżenie do najnowszej wersji | `scripts/update.sh` |
| Coś nie działa | `scripts/check.sh` |
| Zmiana w `proto/` lub w pliku DBC | `scripts/generate.sh`, potem `scripts/build.sh` |
| Zmiana w kodzie serwisu w Go | `scripts/build.sh` |
| Testy lokalne z wirtualnym CAN | `scripts/can.sh up` |
| Interfejsy CAN podnoszone automatycznie przy starcie systemu | `scripts/can.sh install` |
| Uruchomienie serwisów w tle na pojeździe | `scripts/can.sh install`, `scripts/build.sh`, potem `scripts/services.sh install` |
| Zwolnienie miejsca lub czysty start | `scripts/clean.sh` (lub `--all`) |

## Opis skryptów

### `setup.sh [--can] [--services]`
Pierwsza konfiguracja repo. Można go uruchamiać wielokrotnie. Kolejno:
1. sprawdza zależności (`check.sh --deps-only`),
2. klonuje `can-db` i repo zewnętrzne (`sync.sh`),
3. generuje kod (`generate.sh`),
4. pobiera moduły Go (`go mod download`) i robi `uv sync` w każdym `tools/<nazwa>/` z `pyproject.toml`,
5. buduje serwisy (`build.sh`).

Opcja `--can` dodatkowo instaluje konfigurację systemd-networkd dla CAN (`can.sh install`), więc interfejsy są podnoszone od razu i przy każdym starcie. Opcja `--services` instaluje serwisy systemd. Obie wymagają sudo.

### `update.sh [--services] [--ref <tag|commit>]`
Codzienna aktualizacja. Robi `git pull --ff-only`, a potem to samo co `setup.sh`: sync, generowanie, zależności i budowanie. Jeśli masz niezacommitowane zmiany, pomija `git pull` (z ostrzeżeniem). Jeśli gałąź się rozjechała z remote, przerywa i trzeba to rozwiązać ręcznie. Opcja `--services` przeinstalowuje i restartuje **już zainstalowane** serwisy.

Opcja `--ref` służy do wycofania wersji (rollback): zamiast `git pull` robi `git fetch --tags` i `git checkout --detach <tag|commit>`, a potem te same kroki co zwykle. Nieznany ref albo niezacommitowane zmiany przerywają skrypt, zanim cokolwiek się zmieni (przed sync, generowaniem i budowaniem). Na odłączonym HEAD (po `--ref`) zwykłe `update.sh` odmawia z podpowiedzią `git switch main`, żeby wrócić do śledzenia gałęzi.

### `check.sh [opcje]`
Diagnostyka. Nic nie zmienia, tylko raportuje PASS, WARN lub FAIL. Sprawdza:
1. system i obsługę CAN w jądrze,
2. narzędzia (`go`, `buf`, `uv`, `yq`, `ip`, `python3`), poprawność `perla.yaml` i spójność jego wspólnych ustawień,
3. `can-utils` i `cantool`,
4. zawartość monorepo: czy `can-db` jest sklonowane, czy jest `main_dbc`, czy są repo zewnętrzne i wygenerowany kod,
5. `go mod verify`, `go build`, `go vet`, `go test`, test integracyjny MQTT telemetry-uplink (`-tags integration`, tylko gdy jest binarka `mosquitto`, inaczej ostrzeżenie), `buf breaking` i `buf lint`.

Opcje:
- `--deps-only`: tylko punkty 1–3,
- `--skip-build`: pomija `go build`, `go vet` i `go test`,
- `--skip-breaking`: pomija `buf breaking`,
- `--itest`: dodatkowo uruchamia test integracyjny `itest.sh --build` (wymaga podniesionego `vcan0`, nie jest domyślny),
- `--strict`: ostrzeżenia też powodują błąd,
- `-q`: wypisuje tylko problemy.

### `itest.sh [--build] [--keep] [--only N,N]`
Test integracyjny całego stosu na wirtualnym CAN (`vcan0`, bez systemd, bez dotykania `/var/lib/perla`). Startuje z `build/` `can-bridge`, `health-monitor`, `vehicle-state` (z tymczasowym `-state-dir` i zasianym `odometer.json`), `data-logger` i, jeśli jest zainstalowany `mosquitto`, `telemetry-uplink` z tymczasowym brokerem. Na wolnych portach, w losowej kolejności startu (wypisanej, `ITEST_ORDER` ją powtarza). Potem karmi magistralę ramkami (`tools/itest`) i sprawdza 11 scenariuszy z `docs/plan/19-integration-and-acceptance.md`: zimny start, prędkość i przebieg, zanik ramek, bateria JK, usterka `MPPT_NODE`, zabicie `vehicle-state` i `can-bridge`, pliki loggera, publikacja na `messages`, `SIGKILL` zaraz po zapisie przebiegu. Na koniec zatrzymuje wszystkie procesy i usuwa katalog tymczasowy (przy błędzie albo z `--keep` zostaje, ze ścieżką w komunikacie).

Wymaga: `vcan0` (`scripts/can.sh up vcan0`), wygenerowanego kodu (`generate.sh`), zbudowanych binarek (`build.sh` albo `--build`), `uv` i `python3`. Ramki są wysyłane wyłącznie na interfejsy `vcan*`, a drugi równoległy przebieg na tym samym interfejsie jest odrzucany (lock). `--only 2,3` uruchamia wybrane scenariusze (zimny start liczy się zawsze). Szczegóły i zmienne `ITEST_*`: `itest.sh --help`.

### `sync.sh`
Klonuje lub aktualizuje `can-db/` oraz każde repo z listy `external`, ustawiając je na skonfigurowany `ref`. Gałęzie są aktualizowane tylko przez fast-forward. **Nigdy nie nadpisuje twojej pracy.** Repo z lokalnymi zmianami albo z rozjechaną historią jest pomijane z ostrzeżeniem, a skrypt kończy się kodem 1. Foldery `*_ext`, których nie ma już w konfiguracji, są tylko zgłaszane, nie usuwane.

### `generate.sh`
Generuje kod, który **nigdy nie jest commitowany**:
- `services/grpc-gen/`: kod Go z `proto/` (buf),
- `tools/grpc-gen/`: kod Python z `proto/` (buf, razem z `*_pb2_grpc.py`),
- `services/internal/candb/gen/*.dbc.go` (pakiet `candbgen`, wspolny dla wszystkich serwisow przez `services/internal/candb`): kod Go do kodowania i dekodowania ramek, generowany tylko z `can-db/<main_dbc>` (einride `cantool`).

Uruchom po każdej zmianie w `proto/` lub w DBC. Bez sklonowanego `can-db` kończy się błędem.

### `build.sh [nazwa…]`
Kompiluje serwisy Go do `build/<nazwa>`. Bez argumentów buduje każdy `services/<nazwa>/` z pakietem `main`, z pominięciem `*_ext` i `grpc-gen`. Wymaga wcześniej uruchomionego `generate.sh`. Wstrzykuje wersję z `git describe --always --dirty` do `perlakit/status.BuildVersion` (flaga `-ldflags -X`), poza gitem wersja to `dev`.

### `services.sh <polecenie> [nazwa…]`
Zarządza serwisami jako jednostkami systemd (wymaga sudo). Serwis to `services/<nazwa>/` z szablonem `services/<nazwa>/<nazwa>.service`. Jeśli obok jest też `services/<nazwa>/<nazwa>.timer`, instalowany jest jako `perla-<nazwa>.timer` i to timer jest włączany zamiast serwisu (np. `data-archiver`); `restart` restartuje wtedy timer, a nie samo zadanie.

| Polecenie | Działanie |
|-----------|-----------|
| `install` | Kopiuje `build/<nazwa>` do `/usr/local/bin/perla-<nazwa>` i szablon (oraz timer) do `/etc/systemd/system/`, potem włącza i (re)startuje serwis albo jego timer. Instaluje i włącza też `perla.target` (z `deploy/systemd/`) |
| `uninstall` | Zatrzymuje serwis, wyłącza go i usuwa jednostkę oraz binarkę. `perla.target` znika razem z ostatnim serwisem |
| `status` | `systemctl status` |
| `restart` | Restart serwisów |
| `logs` | Śledzenie logów (`journalctl -f`) |

Każda jednostka ma `WantedBy=perla.target` i `PartOf=perla.target`, więc `systemctl start perla.target` uruchamia wszystkie włączone serwisy Perli, a `systemctl stop perla.target` zatrzymuje je wszystkie. Target jest włączony, więc całość wstaje po starcie systemu.

Bez podanej nazwy `install` działa na wszystkie szablony, a pozostałe polecenia na wszystkie zainstalowane serwisy. W szablonie przy instalacji podmieniane są:
- `@BIN@`: ścieżka binarki,
- `@CAN_IFACE@`: `can.interface`,
- `@USER@`: użytkownik, który uruchomił skrypt,
- `@REPO@`: katalog główny repo,
- `@CFG_<KLUCZ>@`: wartość `services.<nazwa>.<klucz>` z `perla.yaml`, a gdy serwis jej nie ustawia, `defaults.<klucz>` (klucz wielkimi literami, `-` → `_`, np. `services.data-logger.fsync_interval` → `@CFG_FSYNC_INTERVAL@`),
- `@ADDR_<SERWIS>@`: `endpoints.<serwis>` (np. `@ADDR_CAN_BRIDGE@`),
- `@PATH_<KLUCZ>@`: `paths.<klucz>` (np. `@PATH_LOGS_DIR@`),
- `@JOB_PERIOD@`: `jobs.<nazwa>` instalowanego serwisu, `@PERIODIC_JOBS@`: wszystkie `jobs` jako `nazwa=okres,...`.

Przed renderowaniem `install` sprawdza spójność wspólnych ustawień (unikalne porty, poprawne `host:port`, ścieżki absolutne, istniejące serwisy w `jobs` i w `critical`/`normal` health-monitora, brak sekcji `services.<nazwa>` bez szablonu) i przerywa przy problemie; to samo sprawdza `check.sh`. Niewypełniony placeholder też przerywa instalację, a klucz `services.<nazwa>.<klucz>`, którego nie używa żaden szablon (np. stary `health_addr` w `perla.local.yaml`), daje ostrzeżenie. Po zmianie ustawień uruchom ponownie `install`.

Przykładowy szablon (skrócony `services/can-bridge/can-bridge.service`):

```ini
[Unit]
Description=Perla CAN bridge (SocketCAN <-> gRPC)
PartOf=perla.target
After=sys-subsystem-net-devices-@CAN_IFACE@.device network.target
StartLimitIntervalSec=0

[Service]
Type=notify
WatchdogSec=5
User=@USER@
ExecStart=@BIN@ -i @CAN_IFACE@ -addr @ADDR_CAN_BRIDGE@ -health-addr @ADDR_HEALTH_MONITOR@ -log-level @CFG_LOG_LEVEL@
Restart=always
RestartSec=1
Nice=-10
CPUWeight=1000

[Install]
WantedBy=perla.target
```

 `Restart=always` razem ze `StartLimitIntervalSec=0` sprawia, że systemd podnosi serwis po każdym zakończeniu i nigdy nie przestaje próbować, np. gdy adapter CAN jest odłączony. Sam interfejs CAN konfiguruje systemd-networkd (`can.sh install`), a nie jednostka serwisu.

### `mosquitto.sh <install|status|render>`
Instaluje konfigurację mostu mosquitto → pitstop, dzięki której dane są kolejkowane przy utracie LTE (szczegóły: `services/telemetry-uplink/README.md`). Szablon `deploy/mosquitto/perla-bridge.conf` jest wypełniany adresem `mosquitto.pitstop_addr` i instalowany jako `/etc/mosquitto/conf.d/perla-bridge.conf` (wymaga sudo).

| Polecenie | Działanie |
|-----------|-----------|
| `install` | Zapisuje drop-in i restartuje `mosquitto.service`. Jeśli drop-in już jest i się różni, pokazuje diff i zostawia poprzedni plik jako `perla-bridge.conf.bak`. Jeśli mosquitto nie wstanie, przywraca poprzedni stan |
| `status` | Porównuje zainstalowany drop-in z wyrenderowanym (diff), sprawdza linię `include_dir` i pokazuje stan `mosquitto.service` |
| `render` | Wypisuje wyrenderowany drop-in na stdout, niczego nie zmienia i nie wymaga roota |

**Nigdy nie zapisuje** `/etc/mosquitto/mosquitto.conf`, tylko go czyta. Dyrektywy, które `mosquitto.conf` albo inny plik w `conf.d/` już ma (`listener`, `persistence_location`, `max_queued_messages`, `max_queued_bytes`), nie są powtarzane w drop-inie, bo mosquitto nie startuje przy zdublowanym `persistence_location`. Brak linii `include_dir /etc/mosquitto/conf.d` w `mosquitto.conf` jest tylko zgłaszany ostrzeżeniem.

### `can.sh <up|down|status|install|uninstall> [interfejs]`
Obsługa interfejsu CAN (domyślnie `can.interface`):
- `up`: interfejs `vcan*` jest tworzony jako wirtualny, każdy inny jest konfigurowany jako prawdziwy adapter z `can.bitrate`; w obu przypadkach interfejs zostaje podniesiony,
- `down`: opuszcza interfejs,
- `status`: pokazuje szczegóły i statystyki,
- `install`: kopiuje pliki z `deploy/systemd-networkd/` do `/etc/systemd/network/` (podmieniając `@CAN_BITRATE@` na `can.bitrate`), włącza `systemd-networkd` i od razu stosuje konfigurację. Od tej pory `vcan0` i każdy adapter `can*` są podnoszone przy każdym starcie systemu,
- `uninstall`: usuwa te pliki. `systemd-networkd` zostaje włączony, a interfejsy zostają w obecnym stanie do restartu.

Wszystkie polecenia poza `status` wymagają sudo. Po `up` bez `install` wirtualny interfejs znika po restarcie komputera.

Pliki w `deploy/systemd-networkd/`:

| Plik | Działanie |
|------|-----------|
| `80-perla-vcan0.netdev` | tworzy wirtualny interfejs `vcan0` |
| `80-perla-vcan0.network` | podnosi `vcan0` |
| `80-perla-can.network` | ustawia bitrate (`@CAN_BITRATE@`) i automatyczny restart po bus-off dla `can*`, potem je podnosi |

systemd-networkd zarządza tylko interfejsami pasującymi do tych plików, więc może działać obok NetworkManagera. Na Fedorze wymaga pakietu `systemd-networkd`.

### `clean.sh [--all] [-y]`
Domyślnie usuwa tylko to, co da się odtworzyć: oba foldery `grpc-gen`, pliki `*.dbc.go`, zawartość `build/` oraz katalogi `.venv` narzędzi. Z `--all` dodatkowo czyści `can-db/` i usuwa klony `*_ext`, **razem z lokalnymi zmianami w nich**, dlatego wcześniej pyta o potwierdzenie. Opcja `-y` pomija to pytanie. Po `clean.sh` uruchom `setup.sh`, żeby wszystko odtworzyć.

### `lib/common.sh`
Biblioteka współdzielona, nie uruchamia się jej bezpośrednio. Ustala katalog główny repo, wczytuje `perla.yaml` z nałożonym `perla.local.yaml` oraz zawiera funkcje logowania (`step`, `ok`, `warn`, `die`), `require_cmd` i `as_root`. Nowe skrypty powinny zaczynać się od:

```bash
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"
load_config   # jeśli skrypt potrzebuje ustawień z perla.yaml
```
