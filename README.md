# FFW-Einsatzbericht-Server

Der FFW-Einsatzbericht-Server ergänzt die [Feuerwehr-Einsatzbericht-App](https://github.com/FFW-AHB/FFW-Einsatzbericht) um eine zentrale Verwaltung. In der deutschsprachigen Weboberfläche lassen sich Mannschaft, Fahrzeuge und Berichtsvorlagen pflegen. `.ffwt`-Vorlagenpakete können heruntergeladen und manuell in die App importiert werden. Der Arbeitsbereich ist vorbereitet; die automatische App-Anbindung und die Verarbeitung von Einsatzberichten sind noch nicht verfügbar.

## Voraussetzungen

- Git und Go ab Version 1.25 zum Erstellen des Servers
- Eine vorbereitete PostgreSQL-Datenbank mit einem eigenen Datenbankkonto, das Tabellen im vorgesehenen Schema anlegen und ändern darf. Getestet wird mit PostgreSQL 15.
- Für den produktiven Betrieb: ein lokaler Reverse-Proxy mit HTTPS. Die folgenden Befehle starten den Server nur lokal zum Ausprobieren.

## Installation auf Debian

Sobald eine Version veröffentlicht ist, steht das Paket `ffw-einsatzbericht-server` für Debian 12 (Bookworm) und Debian 13 (Trixie) auf `amd64` bereit. Binden Sie das [signierte FFW-AHB-Paketarchiv](https://github.com/FFW-AHB/apt-repo#readme) nach dessen Anleitung ein und installieren Sie den Server:

```sh
sudo apt update
sudo apt install ffw-einsatzbericht-server
```

Das Paket installiert den Server und die systemd-Dienstdatei. PostgreSQL und HTTPS werden separat eingerichtet. Folgen Sie für Konfiguration und ersten Start der [Betriebsanleitung](docs/OPERATIONS.md#produktiven-betrieb-vorbereiten).

## Installation aus dem Quellcode

1. Projekt herunterladen und Server erstellen:

   ```sh
   git clone https://github.com/FFW-AHB/FFW-Einsatzbericht-Server.git
   cd FFW-Einsatzbericht-Server
   go build -o ffw-einsatzbericht-server ./cmd/ffw-einsatzbericht-server
   ```

2. Die eigene Datenbankverbindung und die lokale Adresse in derselben Shell hinterlegen. Die Verbindungsadresse enthält gegebenenfalls Zugangsdaten und gehört nicht ins Repository oder in die Shell-Historie.

   ```sh
   printf 'PostgreSQL-Verbindungsadresse: '
   read -r FFW_DATABASE_URL
   export FFW_DATABASE_URL
   export FFW_ORIGIN='http://127.0.0.1:8080'
   export FFW_LISTEN='127.0.0.1:8080'
   export FFW_TOTP_KEY_FILE="$HOME/.config/ffw-einsatzbericht-server/totp.key"
   ```

3. **Nur bei einer Neuinstallation** den Schlüssel für die optionale Zwei-Faktor-Anmeldung erzeugen. Der Befehl überschreibt keine vorhandene Schlüsseldatei. Bewahren Sie den Schlüssel auch bei späteren Aktualisierungen auf.

   ```sh
   mkdir -p "$HOME/.config/ffw-einsatzbericht-server"
   (umask 077; set -C; ./ffw-einsatzbericht-server keygen > "$FFW_TOTP_KEY_FILE")
   ```

4. Den ersten Administrator einrichten und den Server starten. Ersetzen Sie die Beispieldaten durch die gewünschten Angaben.

   ```sh
   ./ffw-einsatzbericht-server bootstrap -first Erika -last Muster -birth 1990-01-01 -username erika
   ./ffw-einsatzbericht-server serve
   ```

   Öffnen Sie den ausgegebenen Einmallink im Browser, um das Passwort zu setzen. Danach ist die Weboberfläche unter <http://127.0.0.1:8080> erreichbar. Geben Sie den Link nur vertraulich weiter, falls Sie das Konto für eine andere Person einrichten.

## Betrieb und Entwicklung

Die [Betriebsanleitung](docs/OPERATIONS.md) beschreibt den produktiven Betrieb mit HTTPS, die Kontowiederherstellung, Datensicherung und Aktualisierungen. Beim Start wendet der Server ausstehende Datenbankmigrationen automatisch an.

Die Tests starten Sie mit `go test ./...`. Für die PostgreSQL-Integrationstests muss `FFW_TEST_DATABASE_URL` auf eine separate, entbehrliche Testdatenbank zeigen.

## Lizenz

Siehe [LICENSE](LICENSE).
