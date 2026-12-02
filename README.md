# HSP-WakeOnLan

Wake-on-LAN-Plugin für HomeSphere. Es weckt Computer im Heimnetz mit Magic Packets und zeigt, ob sie online sind. So lassen sie sich
von Dashboards und aus Automationen einschalten. Plugin-ID: `wakeonlan`. Das Plugin braucht keine Zugangsdaten und keine Rechte
außer UDP-Versand und ausgehenden TCP-Verbindungen im Heimnetz.

## Was es kann

Je konfiguriertem Eintrag legt das Plugin ein Gerät an (Name wie konfiguriert):

| Funktion | Art | Hinweis |
|---|---|---|
| **Einschalten** (en: *Wake*) | Taste | schickt das Magic Packet: 3 Pakete im Abstand von 100 ms |
| **Online** | Binärsensor (Konnektivität) | nur mit `Host`; unbekannt bis zur ersten Prüfung |
| **MAC-Adresse** (en: *MAC address*) | Textsensor, Diagnose | die normalisierte Adresse; standardmäßig deaktiviert |

Die Namen folgen der Systemsprache (de/en). Ein Schalter ist bewusst nicht dabei: Wake-on-LAN kann nur einschalten, nicht ausschalten.

Die Geräte-ID wird aus der MAC-Adresse gebildet (`wol-<mac ohne Trennzeichen>`). Ein Umbenennen behält Verlauf und Zuordnung
(Raum, Dashboards). Die MAC-Adresse steht außerdem als Kennung am Gerät, sodass der Kern dasselbe Gerät aus anderen Plugins erkennen kann.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-WakeOnLan` eintragen. HomeSphere lädt das Paket des neuesten Releases für die
eigene Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht
danach alle 6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

### 1. Wake-on-LAN am Zielgerät einschalten

Der Computer muss das Magic Packet annehmen können, auch wenn er aus ist:

- **BIOS/UEFI:** „Wake on LAN“, „Power On By PCI-E/PCI“ oder „Resume by LAN“ aktivieren; „ErP/EuP“ (Tiefschlaf-Stromsparen) ausschalten.
- **Windows:** Geräte-Manager → Netzwerkadapter → Eigenschaften → *Energieverwaltung*: „Gerät kann den Computer aus dem Ruhezustand
  aktivieren“ und „Nur Magic Packet“ ankreuzen; *Erweitert*: „Wake on Magic Packet“ aktivieren. In den Energieoptionen den
  Schnellstart abschalten (er schaltet nach dem Herunterfahren oft den Empfang ab).
- **Linux:** `sudo ethtool -s <schnittstelle> wol g` (Magic Packet); dauerhaft z. B. über NetworkManager
  (`nmcli connection modify <verbindung> 802-3-ethernet.wake-on-lan magic`) oder eine systemd-`.link`-Datei (`WakeOnLan=magic`).
- **Mac:** Systemeinstellungen → Batterie/Energie → „Ruhezustand für Netzwerkzugriff beenden“.
- WLAN-Geräte lassen sich meist nicht per Magic Packet wecken; der Computer sollte per Kabel am Netz hängen.

### 2. Rechner hinzufügen

Es gibt zwei Wege. Beide lassen sich mischen.

**a) Über „Gerät hinzufügen“ (empfohlen).** In HomeSphere unter **Verwaltung → Geräte & Dienste → Integrationen → Gerät hinzufügen →
„Rechner für Wake on LAN hinzufügen“** genügt die **MAC-Adresse**. Alles Weitere steht unter „Weitere Angaben (optional)“. **Hinzufügen**
(oder Enter im MAC-Feld) legt den Rechner an; das Gerät erscheint sofort in HomeSphere.

| Feld | Pflicht | Regel |
|---|---|---|
| MAC-Adresse | **ja** | `aa:bb:cc:dd:ee:ff`, `aa-bb-cc-dd-ee-ff` oder `aabbccddeeff`, Groß-/Kleinschreibung egal; wird als Kleinbuchstaben mit Doppelpunkten gespeichert. Alles andere wird abgelehnt, ebenso nur Nullen oder nur `f` |
| Name | nein | höchstens 64 Zeichen, keine Steuerzeichen. Ohne Angabe: der Hostname aus der Namensauflösung (ohne Domain), sonst „Rechner dd:ee:ff“ (die letzten drei Bytes der MAC) |
| Host / IP | nein | Hostname oder IP-Adresse für die Online-Prüfung. Ohne Angabe sucht das Plugin die IP zur MAC (siehe unten) |
| Broadcast | nein | IPv4-Adresse, Standard `255.255.255.255` |
| Port | nein | `7` oder `9`, Standard `9` |
| Prüfport | nein | TCP-Port 1–65535 (braucht einen Host, angegeben oder gefunden). Ohne Angabe werden 22, 445, 3389 und 80 versucht; antwortet einer, gilt das Gerät als online |

Das Formular prüft beim Tippen mit denselben Regeln wie das Plugin; das Plugin prüft beim Speichern noch einmal streng. Eine MAC-Adresse, die es
schon gibt (auch aus der Konfiguration), wird mit einer klaren Meldung abgelehnt. Nach dem Hinzufügen zeigt die Seite z. B. „NAS“ (192.168.178.20)
hinzugefügt oder „hinzugefügt, IP nicht gefunden“. Ohne gefundene IP gibt es keine Online-Anzeige (nur die Taste und die MAC); der Rechner muss zum
Finden im Netzwerk eingeschaltet sein. Dann den Eintrag entfernen und mit Host-Angabe neu anlegen.

Die Seite funktioniert auch in der abgeschotteten Ansicht, in der HomeSphere Plugins aus GitHub zeigt (kein Formular-Versand, keine eigenen
Abrufe; Texte und Aktionen laufen über die Schnittstelle von HomeSphere).

Die so angelegten Rechner speichert das Plugin in seinem Datenverzeichnis in `devices.json` (atomar geschrieben, Rechte `0600`). Sie
überstehen Neustarts und Updates des Plugins; ein Sicherungsbild des Datenverzeichnisses sichert sie mit.

Die **Übersichtsseite** des Plugins (Verwaltung → Erweiterungen → Plugins → Wake on LAN) listet alle Rechner nach Name sortiert mit MAC-Adresse,
Host und Online-Zustand und bietet **Wecken** und **Entfernen**. Entfernen geht nur für Rechner, die hier hinzugefügt wurden (das Gerät wird aus
HomeSphere zurückgezogen); Rechner aus der Konfiguration stehen mit dem Hinweis „in der Konfiguration entfernen“ da.

#### Wie die IP zur MAC gefunden wird

Beim Hinzufügen ohne Host liest das Plugin die **Nachbarschaftstabelle (ARP-Tabelle) des Betriebssystems**, auf dem es läuft: unter Linux
`/proc/net/arp`, unter macOS die Ausgabe von `arp -an` (fester Aufruf ohne Shell, Zeitgrenze 5 s). Steht die MAC dort nicht, läuft **einmal** die
Suche (siehe unten) und die Tabelle wird erneut gelesen. Der Name kommt per Reverse-DNS (Zeitgrenze 1 s), falls der Router einen kennt. Die
Plugin-Aktionen `discover` (Liste der Nachbarn, optional mit Suche) und `lookup` (MAC → IP) gibt es weiter, die Oberfläche nutzt sie nicht mehr.

- Die Tabelle enthält nur Geräte, die **kürzlich im Netzwerk gesprochen** haben. Ein Gerät, das seit Stunden schweigt oder ausgeschaltet ist, fehlt.
  Gerade ausgeschaltete Rechner, die man wecken will, stehen oft nicht darin: dann den Rechner einmal einschalten und erst dann hinzufügen, oder die IP unter „Weitere Angaben“ selbst eintragen.
- Die **Suche** füllt die Tabelle auf: ein kurzer Verbindungsversuch (TCP, Port 9, 300 ms) an jede Adresse der **eigenen privaten
  /24-Netze** des Rechners (höchstens zwei Netze mit je höchstens 254 Adressen, höchstens 32 gleichzeitig, insgesamt höchstens 6 Sekunden). Eine
  Ablehnung genügt, das System hat dann schon per ARP nach dem Gerät gefragt. Gescannt wird nur, was an einer eigenen, aktiven Schnittstelle in
  `10.0.0.0/8`, `172.16.0.0/12` oder `192.168.0.0/16` liegt: nie öffentliche Adressen, Loopback, Link-Local oder Docker-/VM-/VPN-Schnittstellen
  (`docker*`, `veth*`, `br-*`, `virbr*`, `tun*`, `utun*`, `wg*` usw.). Ein Netz größer als /24 wird auf das /24 um die eigene Adresse begrenzt.
- **Docker:** Der Container sieht die ARP-Tabelle des Heimnetzes nur mit **Host-Netzwerk** (`network_mode: host`; unter Docker Swarm nicht
  verfügbar). Im Bridge-Netz wird die IP nicht gefunden; die Magic Packets brauchen ohnehin Host-Netzwerk oder eine
  gerichtete Broadcast-Adresse (siehe unten). Auch die Suche über VLAN-Grenzen hinweg findet nur Geräte im eigenen Netz.
- Einen Hersteller zeigt das Plugin nicht an (keine OUI-Datenbank). Unter Windows und anderen Systemen wird die IP nicht gefunden; das Hinzufügen
  funktioniert trotzdem (mit angegebenem Host).

**b) Über die Plugin-Einstellungen.** Unter Verwaltung → Plugins → Wake on LAN die Einstellungen setzen und das Plugin aktivieren.

- `devices`: eine Zeile je Gerät, Felder durch `;` getrennt: `Name;MAC;Host;Broadcast;Port;Prüfport` (Regeln wie in der Tabelle; ein Fehler nennt die
  Nummer des Eintrags, die Einstellungen werden dann nicht übernommen)
- `poll_seconds`: Intervall der Online-Prüfung, 10–3600, Standard 30.

Mittlere Felder dürfen leer bleiben, hintere dürfen fehlen. Beispiele:

```
Büro-PC;AA-BB-CC-DD-EE-FF
NAS;aa:bb:cc:dd:ee:00;nas.lan;192.168.1.255
Spiele-PC;aabbccddee01;192.168.1.30;;9;3389
```

**Zusammenführung.** Konfigurationszeilen und über die Oberfläche hinzugefügte Rechner bilden zusammen eine Liste. Steht dieselbe MAC-Adresse in
beiden, gilt die **Konfigurationszeile**; der Eintrag aus `devices.json` bleibt gespeichert, ist aber verdeckt (die Übersichtsseite und die Aktion
`status` nennen ihn als „shadowed“). Fällt die Zeile weg, tritt der gespeicherte Eintrag wieder in Kraft.

Die Einstellungen gelten sofort, ohne Neustart: neue Einträge erscheinen, entfernte Geräte werden aus HomeSphere zurückgezogen,
ein umbenannter Eintrag behält sein Gerät. Ist die neue Fassung ungültig, bleibt die bisherige in Kraft (der Fehler steht im Log des Plugins).

### 3. Ablauf

- **Einschalten** schickt drei Magic Packets (6 × `0xFF`, dann 16 × MAC) per UDP an Broadcast-Adresse und Port. Die Taste meldet
  Erfolg, sobald die Pakete abgeschickt sind; ob der Rechner tatsächlich aufwacht, sagt nur der Online-Sensor.
- **Online** wird mit einem TCP-Verbindungsaufbau (Zeitgrenze 2 s) geprüft, nicht mit Ping: das braucht keine Root-Rechte.
  Nur eine zustande gekommene Verbindung zählt. Eine abgelehnte Verbindung (Port zu) gilt nicht als Antwort. Ein Rechner ohne
  offenen Dienst auf den geprüften Ports erscheint daher offline: dann einen offenen Port als Prüfport angeben.
- Nach einem Einschalten wird zwei Minuten lang alle 5 Sekunden geprüft, damit „Online“ schnell umspringt, danach wieder im
  eingestellten Intervall.

## Docker und Netzwerk

Magic Packets gehen als **Broadcast** ins Netz. Ein Container im Bridge-Netz erreicht das Heimnetz-Broadcast nicht:

- HomeSphere mit **Host-Netzwerk** betreiben (`network_mode: host`; unter Docker Swarm nicht verfügbar), dann genügt `255.255.255.255`, oder
- eine **gerichtete Broadcast-Adresse** des Zielnetzes angeben, z. B. `192.168.1.255` für `192.168.1.0/24`. Das klappt im Bridge-Netz
  nur, wenn der Docker-Host das Paket ins Heimnetz weiterreicht (Routing, ohne NAT-Filter); im Zweifel Host-Netzwerk nehmen.
- Das Zielgerät muss im selben Layer-2-Netz liegen wie der Rechner, auf dem HomeSphere läuft (oder der Router muss gerichtete
  Broadcasts weiterleiten, was viele aus Sicherheitsgründen abschalten). Über VPN oder VLAN-Grenzen hinweg funktioniert es meist nicht.
- Die Online-Prüfung ist eine normale TCP-Verbindung und braucht nur Routing zum Host.

## Grenzen

- Das Magic Packet hat keine Rückmeldung: „gesendet“ heißt nicht „aufgewacht“.
- Nur Einschalten, kein Ausschalten und kein Ruhezustand.
- Keine SecureOn-Passwörter, kein IPv6, nur UDP-Ports 7 und 9.
- Online ist „ein geprüfter TCP-Port nimmt Verbindungen an“. Eine Firewall, die alle Ports verwirft, lässt den Rechner offline erscheinen.
  Ein ausgeschalteter Rechner mit nicht antwortender Adresse braucht bis zu 2 Sekunden je Prüfung; es laufen höchstens 8 Verbindungsversuche gleichzeitig.
- Nach einem Neustart des Plugins ist „Online“ bis zur ersten Prüfung unbekannt.
- Höchstens 100 Geräte insgesamt (Konfiguration und Oberfläche zusammen).

## Sicherheit

Die Plugin-Aktionen (`status`, `list`, `add`, `remove`, `wake`, `discover`, `lookup`) und die Seiten sind nur für Administratoren. Das Plugin sendet nur UDP an die konfigurierte Broadcast- oder Unicast-IPv4-Adresse auf Port 7 oder 9 und baut TCP-Verbindungen zu den
konfigurierten Hosts auf; nur das Suchen der IP beim Hinzufügen (ohne angegebenen Host) probiert zusätzlich Adressen der eigenen privaten /24-Netze durch, und das Plugin fragt für gefundene Adressen per Reverse-DNS nach Namen (Zeitgrenze je 1 s), sonst nichts. Jede Netzwerkoperation hat eine Zeitgrenze. Das Log enthält höchstens Name, MAC und Host eines
Eintrags und nur bei einer Zustandsänderung (online/offline, erstes Fehlschlagen des Einschaltens). Wer die Plugin-Einstellungen ändern
darf (Administratoren), bestimmt damit, welche Hosts das HomeSphere-System im Netz anspricht. Wer eine Taste bedienen darf, kann den
zugehörigen Rechner einschalten: die Tasten entsprechend in den Rechten absichern.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/wakeonlan-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests brauchen nur Loopback: ein UDP-Empfänger nimmt die Magic Packets entgegen, TCP-Listener auf 127.0.0.1 und ein geschlossener
Port stehen für online und offline, die Uhr der Schnellprüfung ist eingespeist.

Die Seiten liegen in `plugin/ui/wol-page.js` (ein ES-Modul ohne Build-Schritt, Texte aus `plugin/i18n`). Warum eine Textzeile in den Einstellungen statt einer Liste von Objekten: Das Konfigurationsformular des Kerns bearbeitet Listen aus Texten (eine Zeile je
Eintrag), Listen aus Objekten zeigt es nur lesend an. Deshalb steckt ein Gerät in einer Zeile.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.
