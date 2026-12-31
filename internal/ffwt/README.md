# FFWT-Prüfung

`Validate` prüft ein vollständiges `.ffwt`-Archiv im Speicher und gibt die importierbaren Vorlagenversionen in Manifest-Reihenfolge als ID, Version, Name und Digest zurück. Bei einem Fehler liefert es keine Teilergebnisse. HTML und CSS werden nur geparst und geprüft; die Prüfung rendert keine Vorlagen und führt keine hochgeladenen Inhalte aus. Das Paket benötigt weder die App noch zusätzliche Go-Module.

## Herkunft und Abgrenzung

Quelle: [FFW-AHB/FFW-Einsatzbericht, Revision `3370760919a9f91fddb418a67914e0170f785ace61a99f040ca39c9ac7dc9223`](https://github.com/FFW-AHB/FFW-Einsatzbericht/tree/3370760919a9f91fddb418a67914e0170f785ace61a99f040ca39c9ac7dc9223). [LICENSE.app](LICENSE.app) enthält die unveränderte MIT-Lizenz der App.

- [`internal/pinned/importer.go`](internal/pinned/importer.go) übernimmt aus `internal/reporttemplate/manager.go` die Formattypen und Archivgrenzen (Zeilen 31–213), die Prüfschritte von `Manager.Import` (471–558) und die von ihm erreichbaren Prüffunktionen (560–1264, 1284–1551, 1626–1633, 1803–1810, 1820–1998, 2109–2129). `validateDateMapping` stammt aus `internal/reporttemplate/datetime.go` (41–60). Aus den übernommenen Prüffunktionen entfällt nur der Zweig für `[]model.Photo`: JSON kann ein Vorlagen-Default nicht in diesem App-internen Go-Typ liefern.
- `Import` bildet die Prüfung gegen ein **frisches App-Register** nach. Es enthält keine App-Persistenz, keine Installation und keine Prüfungen gegen lokale App-Bestände oder Löschmarker. [`core.go`](internal/pinned/core.go) enthält ausschließlich die sechs vom Original über `reporttemplate.Open` und `List` gelieferten Core-Referenzen. Wie in der App führt ein abweichender Digest für ein belegtes ID-/Versionspaar zum Konflikt; eine identische Referenz wird nicht erneut importiert. Andere Versionen derselben ID werden nicht pauschal gesperrt.
- Die Servergrenze von 10 MiB für das komprimierte Archiv wird vor dem App-Prüfpfad angewendet. Dessen Grenzen für Einträge, entpackte Daten und Kompressionsverhältnis bleiben unverändert.
- [`testdata/neutral-templates.ffwt`](testdata/neutral-templates.ffwt) ist die unveränderte, fiktive MIT-Beispieldatei `examples/neutral-templates.ffwt` derselben Revision; sie enthält keine Echtdaten. Der Test fixiert den Datei-Hash und die vom App-Import gelieferten Vorlagen-Metadaten.

Bei Änderung der Quellrevision die vom Import erreichbaren Prüfschritte vergleichen, die Core-Referenzen aus einem frischen Register der neuen Revision erneut auslesen und das Beispiel durch Originalimport und Serverprüfung schicken. Die Server-Tests laufen unabhängig von einer App-Arbeitskopie: `go test ./internal/ffwt/...`.
