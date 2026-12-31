# Betriebsanleitung

## Produktiven Betrieb vorbereiten

Installieren Sie das [Debian-Paket](../README.md#installation-auf-debian) oder [erstellen Sie den Server aus dem Quellcode](../README.md#installation-aus-dem-quellcode). Betreiben Sie ihn ohne Root-Rechte. Richten Sie eine dauerhaft gespeicherte PostgreSQL-Datenbank getrennt vom Dienst ein. Das Datenbankkonto braucht die für die Migrationen erforderlichen Rechte in seiner Datenbank und seinem Schema, aber keine Superuser-Rechte. Verwenden Sie für entfernte Datenbanken TLS mit Zertifikatsprüfung.

Setzen Sie für den produktiven Betrieb einen lokalen Reverse-Proxy mit HTTPS vor den Server. Der Go-Dienst bleibt nur über die Loopback-Adresse erreichbar. `FFW_ORIGIN` muss der öffentlichen Adresse entsprechen, etwa `https://berichte.example.org`: mit Protokoll und ggf. abweichendem Port, ohne Pfad oder abschließenden Schrägstrich. Einfaches HTTP ist nur zum lokalen Ausprobieren vorgesehen. Begrenzen Sie Anmelde- und Einrichtungsanfragen je Client am Proxy (`POST /login`, `/login/otp`, `/setup`, `/account/totp/*`). Der Go-Dienst begrenzt zusätzlich die Anzahl der Versuche pro Konto und insgesamt, ohne vom Browser übermittelte Weiterleitungsheader zu verwenden. Protokollieren Sie bei Einrichtungslinks keine Abfrageparameter, vollständigen URLs oder Anfrageinhalte.

| Umgebungsvariable | Bedeutung |
| --- | --- |
| `FFW_DATABASE_URL` | PostgreSQL-Verbindungsadresse einschließlich erforderlicher TLS-Einstellungen. Vertraulich behandeln. |
| `FFW_ORIGIN` | Öffentliche Adresse des Servers, auch für Einmallinks. |
| `FFW_LISTEN` | Lokale IP-Adresse und Port; Vorgabe: `127.0.0.1:8080`. |
| `FFW_TOTP_KEY_FILE` | Datei mit dem dauerhaften, Base64-kodierten 32-Byte-Schlüssel. Auch dann erforderlich, wenn noch niemand die Zwei-Faktor-Anmeldung aktiviert hat. Empfohlen: `/etc/ffw-einsatzbericht-server/totp.key`. |

### Dienst aus dem Debian-Paket einrichten

Legen Sie nur bei einer Neuinstallation die Konfiguration aus der Paketvorlage an. Überschreiben Sie keine vorhandenen Dateien:

```sh
sudo install -d -m 0700 /etc/ffw-einsatzbericht-server
sudo test ! -e /etc/ffw-einsatzbericht-server/server.env && sudo install -m 0600 /usr/share/ffw-einsatzbericht-server/server.env.example /etc/ffw-einsatzbericht-server/server.env
sudoedit /etc/ffw-einsatzbericht-server/server.env
sudo sh -c 'umask 077; set -C; /usr/bin/ffw-einsatzbericht-server keygen > /etc/ffw-einsatzbericht-server/totp.key'
```

Tragen Sie die PostgreSQL-Verbindungsadresse und die öffentliche HTTPS-Adresse ein. systemd liest die Konfiguration als `root` und stellt den Schlüssel dem unprivilegierten Dienst als separate Zugangsdaten bereit. Konfigurations- und Schlüsseldatei bleiben `root:root` mit Modus `0600`. Nach der Einrichtung starten Sie den Dienst und richten den ersten Administrator mit `bootstrap` ein:

```sh
sudo systemctl enable --now ffw-einsatzbericht-server.service
sudo systemctl status ffw-einsatzbericht-server.service
```

### Konfiguration bei einem eigenen Dienst

Legen Sie sie unter `/etc/ffw-einsatzbericht-server` ab. Verwenden Sie bei einer eigenen systemd-Dienstdatei beispielsweise ein nur für `root` lesbares `EnvironmentFile` (`0600`). Setzen Sie `ExecStart` auf den absoluten Programmpfad mit dem Argument `serve`. Das Dienstkonto muss die Schlüsseldatei lesen, darf sie aber nicht ändern können. Beispiel: `root:<Dienstgruppe>` als Eigentümer und Gruppe, Dateimodus `0640` und für die Dienstgruppe zugängliches Verzeichnis. Weder Konfiguration noch Schlüssel gehören in die Versionsverwaltung oder mit ihren Inhalten auf die Kommandozeile. Schalten Sie die Shell-Ablaufverfolgung für Wartungsbefehle aus. Das Programm liest die Umgebungsvariablen, aber nicht automatisch Dateien unter `/etc`. Stellen Sie bei Wartungsbefehlen die benötigten Variablen geschützt bereit und prüfen Sie, welche Datenbank angesprochen wird. Bei einer Paketinstallation liegt das Programm unter `/usr/bin/ffw-einsatzbericht-server`; `bootstrap` benötigt `FFW_DATABASE_URL` und `FFW_ORIGIN`, aber keinen Schlüssel.

### Schlüssel bei einem eigenen Dienst einmalig erzeugen

Führen Sie das nur bei einer Neuinstallation in einer privilegierten Shell aus, nachdem Sie das geschützte Konfigurationsverzeichnis angelegt haben. Das erstellte Programm muss im aktuellen Verzeichnis liegen:

```sh
(
  umask 077
  set -C
  ./ffw-einsatzbericht-server keygen > /etc/ffw-einsatzbericht-server/totp.key
)
```

`keygen` schreibt auf die Standardausgabe; `set -C` verhindert, dass eine vorhandene reguläre Datei überschrieben wird. Brechen Sie bei einem Fehler ab: Bei der ersten Erzeugung kann eine leere Datei zurückbleiben. Setzen Sie anschließend die Leserechte für den Dienst wie oben beschrieben und sichern Sie die Datei geschützt. **Erzeugen Sie keinen Ersatzschlüssel für eine bestehende Installation.** Ohne den ursprünglichen Schlüssel lassen sich die gespeicherten Geheimnisse der Zwei-Faktor-Anmeldung nicht mehr lesen. Alle Instanzen mit derselben Datenbank brauchen denselben Schlüssel.

## Datenbank einrichten und ersten Administrator einladen

`serve` wendet vor dem Start des Webservers alle fehlenden, versionierten Datenbankmigrationen an. Migrationen und ihre Versionsvermerke werden gemeinsam in einer Transaktion gespeichert. Schlägt sie fehl, wird der gesamte aktuelle Durchlauf zurückgesetzt; nur frühere, bereits abgeschlossene Durchläufe bleiben bestehen. `migrate` führt denselben Vorgang ohne Webserver aus. Untersuchen Sie bei einem Fehler die erste Fehlermeldung, statt den Dienst wiederholt zu starten oder die Migrationshistorie von Hand zu ändern.

Führen Sie auf der vorbereiteten leeren Datenbank folgende Befehle mit der vorgesehenen Konfiguration aus. Ersetzen Sie die Beispieldaten. Bewahren Sie echte Mitgliedsdaten nicht im Shell-Verlauf oder in gemeinsam genutzten Protokollen auf.

```sh
./ffw-einsatzbericht-server migrate
./ffw-einsatzbericht-server bootstrap -first Erika -last Muster -birth 1990-01-01 -username erika
./ffw-einsatzbericht-server serve
```

Nutzen Sie im produktiven Betrieb die Dienstverwaltung statt des Starts im Vordergrund. Übermitteln Sie den Einmallink vertraulich; die empfangende Person setzt damit ihr Passwort über die konfigurierte HTTPS-Adresse. Behandeln Sie den Link wie ein Passwort. `bootstrap` ist kein Aktualisierungsschritt. Im Notfall kann der Befehl einen Administrator anlegen, wenn kein Administrator ein eingerichtetes Passwort hat. Stellen Sie ein bestehendes Konto stattdessen mit `reinvite` wieder her.

## Fahrzeuge und Berichtsvorlagen verwalten

Unter **Verwaltung → Fahrzeuge** ändern Sie die Reihenfolge am Ziehgriff wie in der App. Alternativ verschieben Sie ein Fahrzeug über die Schaltflächen ↑ und ↓. Jede Änderung wird sofort gespeichert. Neue Fahrzeuge werden unten angehängt; beim Umbenennen bleibt die Position erhalten.

Unter **Verwaltung** finden Sie die Bereiche **Mannschaft**, **Fahrzeuge** und **Berichtsvorlagen**. Fahrzeuge werden über ihre Bezeichnung gepflegt. Berichtsvorlagen werden als unveränderte `.ffwt`-Dateien in PostgreSQL gespeichert und beim Hochladen geprüft. Ein Paket kann mehrere Vorlagen enthalten. Die Aktivierung gilt für das ganze Paket, ist zunächst aus und löst keine Übertragung aus. Auch ein inaktives Paket lässt sich herunterladen und anschließend manuell in die App importieren. Das Löschen auf dem Server verändert keine bereits installierten App-Vorlagen. Bei einer geänderten Vorlage muss eine neue Version vergeben werden; die Kennung und Version einer gelöschten Vorlage bleiben an den ursprünglichen Inhalt gebunden.

Ein Vorlagenpaket darf höchstens 10 MiB groß sein. Lassen Sie am Reverse-Proxy für `POST /admin/templates/upload` mindestens 10 MiB plus 64 KiB für den Formularrahmen zu. Datenbanksicherungen enthalten auch die gespeicherten Vorlagenpakete.

## Kontozugang wiederherstellen

Die Zwei-Faktor-Anmeldung per zeitbasiertem Einmalcode (TOTP) ist für neue Konten ausgeschaltet. Nutzer können sie in den Kontoeinstellungen aktivieren. Die dabei angezeigten Wiederherstellungscodes erscheinen nur einmal und sollten sicher getrennt von der App für Einmalcodes aufbewahrt werden. Ist die App nicht verfügbar, kann die Person mit ihrem Passwort und einem unverbrauchten Wiederherstellungscode auf ihr Konto zugreifen.

Bei einem vergessenen Passwort oder abgelaufenen Einmallink ermitteln Sie das Konto anhand von Mitgliedskennung und Benutzername. Prüfen Sie die Identität der Person nach dem in Ihrer Organisation vorgesehenen Verfahren. Erstellen Sie dann einen neuen Link in der Kommandozeile. Das bisherige Passwort, der alte Link und laufende Sitzungen werden ungültig. Setzen Sie die Zwei-Faktor-Anmeldung nur dann mit zurück, wenn weder die App für Einmalcodes noch ein Wiederherstellungscode verfügbar ist.

```sh
./ffw-einsatzbericht-server reinvite -id MITGLIEDSKENNUNG -username BENUTZERNAME
./ffw-einsatzbericht-server reinvite -id MITGLIEDSKENNUNG -username BENUTZERNAME -reset-totp
```

Der zweite Befehl deaktiviert zusätzlich die Zwei-Faktor-Anmeldung und macht die bisherigen Wiederherstellungscodes ungültig. Nach dem Einlösen des Links kann die Person den zweiten Faktor neu einrichten. `-reset-totp` ersetzt keine Identitätsprüfung. Halten Sie die Uhren von Server und Geräten synchron. Wenn plötzlich mehrere eingerichtete Konten betroffen sind, prüfen Sie zuerst die Uhrzeit und den konfigurierten Schlüssel. Stellen Sie bei Schlüsselverlust das Original aus der geschützten Sicherung wieder her. Fehlt es, müssen Sie die betroffenen Konten einzeln zurücksetzen und neu einrichten. Ein Austausch der Schlüsseldatei ist kein Verfahren zur Schlüsselrotation.

## Datensicherung und Wiederherstellung

- Sichern Sie PostgreSQL mitsamt Migrationshistorie, Konten und Mitgliedsdaten, die Konfiguration und den zugehörigen Schlüssel. Bewahren Sie außerdem die eingesetzte Programmversion sowie die selbst verwalteten Dienst- und Proxy-Dateien auf. Dokumentieren Sie Sicherungszeitpunkt und Programmversion gemeinsam.
- Speichern Sie Sicherungen verschlüsselt und zugriffsgeschützt. Der Datenbankabzug enthält personenbezogene Daten. Sichern Sie den Schlüssel getrennt mit eigener Zugriffskontrolle. Veröffentlichen Sie weder Sicherungen noch Geheimnisse in Supportanfragen. Verwenden Sie eine geschützte PostgreSQL-Dienst- und Passwortdatei oder Ihren Sicherungsdienst anstelle von Zugangsdaten als Kommandozeilenargumente.
- Erstellen Sie logische Sicherungen mit `pg_dump --format=custom` und einem kompatiblen PostgreSQL-Client. Prüfen Sie das Archiv mit `pg_restore --list` und stellen Sie es regelmäßig in eine separate, leere Datenbank mit den benötigten Rollen und Eigentumsrechten wieder her. Die Auflistung allein ist kein Wiederherstellungstest. Prüfen Sie die Wiederherstellung mit passendem Programm und Schlüssel außerhalb des produktiven Betriebs, einschließlich einer Anmeldung mit zweitem Faktor. Falls Sie zeitpunktbezogene Wiederherstellung einsetzen, testen Sie auch diese.

## Aktualisieren und zur vorherigen Version zurückkehren

1. Lesen Sie die Versionshinweise und prüfen Sie Änderungen an Konfiguration und Schema. Proben Sie Aktualisierung und Wiederherstellung vorab an einer isolierten Datenbankkopie mit dem vorhandenen Schlüssel. Stoppen Sie im Wartungsfenster den Dienst und andere schreibende Zugriffe vor der Sicherung. Bewahren Sie die alte Version und ihre Dienstdatei auf.
2. Ersetzen Sie das Programm und bei Bedarf die Dienstdatei. Lassen Sie systemd eine geänderte Dienstdatei neu einlesen. Behalten Sie `/etc/ffw-einsatzbericht-server`, den Schlüssel und die unveränderte Datenbankverbindung bei. Falls Sie die Migration getrennt prüfen möchten, führen Sie `migrate` bei gestopptem Dienst mit der neuen Version aus; andernfalls übernimmt `serve` das beim Start. Bleiben Sie bei einem Fehler im Wartungsmodus und prüfen Sie die gespeicherten Schemaversionen.
3. Prüfen Sie den Start, die öffentliche HTTPS-Adresse und die Anmeldung mit den passenden Berechtigungen. Prüfen Sie auch ein Konto mit aktivierter Zwei-Faktor-Anmeldung, bevor Sie den Dienst wieder freigeben. Legen Sie bei einer Aktualisierung keinen neuen ersten Administrator an und löschen Sie weder Konten noch Datenbank.
4. Halten Sie bei einer Rückkehr zur vorherigen Version den Dienst an und sichern Sie den fehlgeschlagenen Stand samt bereinigten Protokollen separat. Tauschen Sie nur dann ausschließlich Programm und Dienstdatei zurück, wenn die alte Version Schema und Konfiguration nachweislich unterstützt. Andernfalls stellen Sie die Sicherung vor der Aktualisierung in einer separaten leeren Datenbank wieder her, nutzen die dazu passende Konfiguration und den zugehörigen Schlüssel und verbinden die alte Version mit dieser Datenbank. Prüfen Sie Start und Anmeldung vor der Freigabe. Die Sicherung enthält keine danach erfolgten Schreibzugriffe; behalten Sie den neueren Datenstand für einen späteren Abgleich. Ein Programm-Downgrade macht keine Migration rückgängig.

### Debian-Pakete und Veröffentlichungen

Das Paket liefert das Programm und die systemd-Dienstdatei. Konfiguration und Schlüssel unter `/etc/ffw-einsatzbericht-server` sowie die getrennt betriebene PostgreSQL-Datenbank bleiben bei Aktualisierung und Neuinstallation erhalten. Paket-Skripte ersetzen weder den Schlüssel noch setzen sie Konten oder die Datenbank zurück. Sichern Sie vor einer Aktualisierung Datenbank, Konfiguration und Schlüssel wie oben beschrieben.

Ein veröffentlichter Git-Tag im Format `vMAJOR.MINOR.PATCH` startet den Ablauf. Dieser prüft den getaggten Quellstand mit PostgreSQL, baut das `amd64`-Paket und prüft das Paket auf Debian Bookworm und Trixie. Erst danach veröffentlicht er `.deb` und `.deb.sha256` auf GitHub und stößt mit `APT_REPO_DISPATCH_TOKEN` den Neuaufbau des [FFW-AHB-Paketarchivs](https://github.com/FFW-AHB/apt-repo) über `apt-release-published` an. Das Paketarchiv lädt die geprüften Dateien aus der GitHub-Veröffentlichung; der Server-Ablauf schreibt nicht direkt in den APT-Index. Die tatsächliche Verfügbarkeit lässt sich nach Abschluss beider Abläufe mit `apt-cache policy ffw-einsatzbericht-server` prüfen.
