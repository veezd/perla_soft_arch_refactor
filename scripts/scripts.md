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
| `services.<nazwa>.<klucz>` | Ustawienia serwisu systemd, wstawiane do jego szablonu jako `@CFG_<KLUCZ>@` przy `services.sh install` |

Repo z `external` trafiają do `tools/<name>_ext` albo `services/<name>_ext` i są ignorowane przez gita. Skrypty tylko je klonują, niczego w nich nie budują.

**Ustawienia lokalne:** utwórz `perla.local.yaml` (ignorowany przez gita) i wpisz tylko klucze, które chcesz zmienić:

```yaml
can:
  interface: can0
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
| Uruchomienie serwisów w tle na pojeździe | `scripts/build.sh`, potem `scripts/services.sh install` |
| Zwolnienie miejsca lub czysty start | `scripts/clean.sh` (lub `--all`) |

## Opis skryptów

### `setup.sh [--can] [--services]`
Pierwsza konfiguracja repo. Można go uruchamiać wielokrotnie. Kolejno:
1. sprawdza zależności (`check.sh --deps-only`),
2. klonuje `can-db` i repo zewnętrzne (`sync.sh`),
3. generuje kod (`generate.sh`),
4. pobiera moduły Go (`go mod download`) i robi `uv sync` w każdym `tools/<nazwa>/` z `pyproject.toml`,
5. buduje serwisy (`build.sh`).

Opcja `--can` dodatkowo podnosi interfejs CAN, a `--services` instaluje serwisy systemd. Obie wymagają sudo.

### `update.sh [--services]`
Codzienna aktualizacja. Robi `git pull --ff-only`, a potem to samo co `setup.sh`: sync, generowanie, zależności i budowanie. Jeśli masz niezacommitowane zmiany, pomija `git pull` (z ostrzeżeniem). Jeśli gałąź się rozjechała z remote, przerywa i trzeba to rozwiązać ręcznie. Opcja `--services` przeinstalowuje i restartuje **już zainstalowane** serwisy.

### `check.sh [opcje]`
Diagnostyka. Nic nie zmienia, tylko raportuje PASS, WARN lub FAIL. Sprawdza:
1. system i obsługę CAN w jądrze,
2. narzędzia (`go`, `buf`, `uv`, `yq`, `ip`, `python3`) i poprawność `perla.yaml`,
3. `can-utils` i `cantool`,
4. zawartość monorepo: czy `can-db` jest sklonowane, czy jest `main_dbc`, czy są repo zewnętrzne i wygenerowany kod,
5. `go mod verify`, `go build`, `buf breaking` i `buf lint`.

Opcje:
- `--deps-only`: tylko punkty 1–3,
- `--skip-build`: pomija `go build`,
- `--skip-breaking`: pomija `buf breaking`,
- `--strict`: ostrzeżenia też powodują błąd,
- `-q`: wypisuje tylko problemy.

### `sync.sh`
Klonuje lub aktualizuje `can-db/` oraz każde repo z listy `external`, ustawiając je na skonfigurowany `ref`. Gałęzie są aktualizowane tylko przez fast-forward. **Nigdy nie nadpisuje twojej pracy.** Repo z lokalnymi zmianami albo z rozjechaną historią jest pomijane z ostrzeżeniem, a skrypt kończy się kodem 1. Foldery `*_ext`, których nie ma już w konfiguracji, są tylko zgłaszane, nie usuwane.

### `generate.sh`
Generuje kod, który **nigdy nie jest commitowany**:
- `services/grpc-gen/`: kod Go z `proto/` (buf),
- `tools/grpc-gen/`: kod Python z `proto/` (buf, razem z `*_pb2_grpc.py`),
- `services/can-bridge/internal/can-dbc-gen/*.dbc.go`: kod Go do kodowania i dekodowania ramek, generowany tylko z `can-db/<main_dbc>` (einride `cantool`).

Uruchom po każdej zmianie w `proto/` lub w DBC. Bez sklonowanego `can-db` kończy się błędem.

### `build.sh [nazwa…]`
Kompiluje serwisy Go do `build/<nazwa>`. Bez argumentów buduje każdy `services/<nazwa>/` z pakietem `main`, z pominięciem `*_ext` i `grpc-gen`. Wymaga wcześniej uruchomionego `generate.sh`.

### `services.sh <polecenie> [nazwa…]`
Zarządza serwisami jako jednostkami systemd (wymaga sudo). Serwis to `services/<nazwa>/` z szablonem `services/<nazwa>/<nazwa>.service`. Jeśli obok jest też `services/<nazwa>/<nazwa>.timer`, instalowany jest jako `perla-<nazwa>.timer` i to timer jest włączany zamiast serwisu (np. `data-archiver`); `restart` restartuje wtedy timer, a nie samo zadanie.

| Polecenie | Działanie |
|-----------|-----------|
| `install` | Kopiuje `build/<nazwa>` do `/usr/local/bin/perla-<nazwa>` i szablon (oraz timer) do `/etc/systemd/system/`, potem włącza i (re)startuje serwis albo jego timer |
| `uninstall` | Zatrzymuje serwis, wyłącza go i usuwa jednostkę oraz binarkę |
| `status` | `systemctl status` |
| `restart` | Restart serwisów |
| `logs` | Śledzenie logów (`journalctl -f`) |

Bez podanej nazwy `install` działa na wszystkie szablony, a pozostałe polecenia na wszystkie zainstalowane serwisy. W szablonie przy instalacji podmieniane są:
- `@BIN@`: ścieżka binarki,
- `@CAN_IFACE@`: `can.interface`,
- `@USER@`: użytkownik, który uruchomił skrypt,
- `@CFG_<KLUCZ>@`: wartość `services.<nazwa>.<klucz>` z `perla.yaml` (klucz wielkimi literami, `-` → `_`, np. `services.data-logger.fsync_interval` → `@CFG_FSYNC_INTERVAL@`). Brak wartości dla użytego placeholdera przerywa instalację. Po zmianie ustawień uruchom ponownie `install`.

Przykładowy szablon:

```ini
[Unit]
Description=Perla CAN bridge
After=network.target

[Service]
User=@USER@
ExecStart=@BIN@ -i @CAN_IFACE@
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

### `can.sh <up|down|status> [interfejs]`
Obsługa interfejsu CAN (domyślnie `can.interface`):
- `up`: interfejs `vcan*` jest tworzony jako wirtualny, każdy inny jest konfigurowany jako prawdziwy adapter z `can.bitrate`; w obu przypadkach interfejs zostaje podniesiony,
- `down`: opuszcza interfejs,
- `status`: pokazuje szczegóły i statystyki.

`up` i `down` wymagają sudo. Po restarcie komputera wirtualny interfejs znika, więc trzeba ponownie uruchomić `scripts/can.sh up`.

### `clean.sh [--all] [-y]`
Domyślnie usuwa tylko to, co da się odtworzyć: oba foldery `grpc-gen`, pliki `*.dbc.go`, zawartość `build/` oraz katalogi `.venv` narzędzi. Z `--all` dodatkowo czyści `can-db/` i usuwa klony `*_ext`, **razem z lokalnymi zmianami w nich**, dlatego wcześniej pyta o potwierdzenie. Opcja `-y` pomija to pytanie. Po `clean.sh` uruchom `setup.sh`, żeby wszystko odtworzyć.

### `lib/common.sh`
Biblioteka współdzielona, nie uruchamia się jej bezpośrednio. Ustala katalog główny repo, wczytuje `perla.yaml` z nałożonym `perla.local.yaml` oraz zawiera funkcje logowania (`step`, `ok`, `warn`, `die`), `require_cmd` i `as_root`. Nowe skrypty powinny zaczynać się od:

```bash
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"
load_config   # jeśli skrypt potrzebuje ustawień z perla.yaml
```
